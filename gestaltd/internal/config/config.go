package config

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/valon-technologies/gestalt/server/core"
	"github.com/valon-technologies/gestalt/server/core/catalog"
	coreworkflow "github.com/valon-technologies/gestalt/server/core/workflow"
	providermanifestv1 "github.com/valon-technologies/gestalt/server/sdk/providermanifest/v1"
	"github.com/valon-technologies/gestalt/server/services/apps/operationexposure"
	"github.com/valon-technologies/gestalt/server/services/apps/packageio"
	"gopkg.in/yaml.v3"
)

// Callback paths must match the routes registered in server.go.
const (
	AuthCallbackPath        = "/api/v1/auth/login/callback"
	IntegrationCallbackPath = "/api/v1/auth/callback"
)

const (
	DefaultProviderRepo = "github.com/valon-technologies/gestalt-providers"

	DefaultIndexedDBProvider           = DefaultProviderRepo + "/indexeddb/relationaldb"
	DefaultIndexedDBVersion            = "0.0.1-alpha.3"
	DefaultExternalCredentialsProvider = DefaultProviderRepo + "/externalcredentials/default"
	DefaultExternalCredentialsVersion  = "0.0.1-alpha.2"
	DefaultRootAppProvider             = DefaultProviderRepo + "/app/default"
	DefaultRootAppVersion              = "0.0.1-alpha.1"
	DefaultProviderInstance            = "default"
)

const AppConnectionName = core.AppConnectionName
const AppConnectionAlias = core.AppConnectionAlias
const ConfigAPIVersion = "gestaltd.config/v8"

type Config struct {
	APIVersion                   string                                      `yaml:"apiVersion,omitempty"`
	ProviderRepositories         map[string]ProviderRepositoryConfig         `yaml:"providerRepositories,omitempty"`
	ProviderSnapshotRepositories map[string]ProviderSnapshotRepositoryConfig `yaml:"providerSnapshotRepositories,omitempty"`
	AppRegistries                map[string]AppRegistryConfig                `yaml:"appRegistries,omitempty"`
	Server                       ServerConfig                                `yaml:"server"`
	Authorization                AuthorizationConfig                         `yaml:"authorization,omitempty"`
	Connections                  map[string]*ConnectionDef                   `yaml:"connections,omitempty"`
	Providers                    ProvidersConfig                             `yaml:"providers"`
	Runtime                      RuntimeConfig                               `yaml:"runtime,omitempty"`
	Workflows                    WorkflowsConfig                             `yaml:"workflows,omitempty"`
	Apps                         map[string]*ProviderEntry                   `yaml:"apps,omitempty"`
}

type ProviderRepositoryConfig struct {
	URL string `yaml:"url,omitempty"`
}

type ProviderSnapshotRepositoryConfig struct {
	URL        string                                  `yaml:"url,omitempty"`
	GestaltRef string                                  `yaml:"gestaltRef,omitempty"`
	Auth       ProviderSnapshotRepositoryAuth          `yaml:"auth,omitempty"`
	Publish    ProviderSnapshotRepositoryPublishConfig `yaml:"publish,omitempty"`
}

type ProviderSnapshotRepositoryAuth string

const ProviderSnapshotRepositoryAuthGCPADC ProviderSnapshotRepositoryAuth = "gcpADC"

type ProviderSnapshotRepositoryPublishConfig struct {
	PathLayout string                                  `yaml:"pathLayout,omitempty"`
	Immutable  bool                                    `yaml:"immutable,omitempty"`
	Storage    ProviderSnapshotRepositoryStorageConfig `yaml:"storage,omitempty"`
}

type ProviderSnapshotRepositoryStorageConfig struct {
	Kind string `yaml:"kind,omitempty"`
	URL  string `yaml:"url,omitempty"`
}

type ProvidersConfig struct {
	Identity            map[string]*ProviderEntry `yaml:"identity,omitempty"`
	Authorization       map[string]*ProviderEntry `yaml:"authorization,omitempty"`
	ExternalCredentials map[string]*ProviderEntry `yaml:"externalCredentials,omitempty"`
	Secrets             map[string]*ProviderEntry `yaml:"secrets,omitempty"`
	Telemetry           map[string]*ProviderEntry `yaml:"telemetry,omitempty"`
	Audit               map[string]*ProviderEntry `yaml:"audit,omitempty"`
	IndexedDB           map[string]*ProviderEntry `yaml:"indexeddb,omitempty"`
	Cache               map[string]*ProviderEntry `yaml:"cache,omitempty"`
	S3                  map[string]*ProviderEntry `yaml:"s3,omitempty"`
	Workflow            map[string]*ProviderEntry `yaml:"workflow,omitempty"`
	Agent               map[string]*ProviderEntry `yaml:"agent,omitempty"`
}

type RuntimeConfig struct {
	Providers map[string]*RuntimeProviderEntry `yaml:"providers,omitempty"`
}

type RuntimeProviderDriver string

const RuntimeProviderDriverLocal RuntimeProviderDriver = "local"

type RuntimeProviderEntry struct {
	ProviderEntry `yaml:",inline"`
	Driver        RuntimeProviderDriver `yaml:"driver,omitempty"`
}

type runtimeProviderEntryYAML struct {
	providerEntryYAML `yaml:",inline"`
	Driver            RuntimeProviderDriver `yaml:"driver,omitempty"`
}

func (e *RuntimeProviderEntry) UnmarshalYAML(value *yaml.Node) error {
	var raw runtimeProviderEntryYAML
	if err := decodeYAMLNodeKnownFields(value, &raw); err != nil {
		return err
	}
	entry, err := raw.decode()
	if err != nil {
		return err
	}
	*e = RuntimeProviderEntry{
		ProviderEntry: entry,
		Driver:        raw.Driver,
	}
	return nil
}

type HostProviderKind string

const (
	HostProviderKindIdentity            HostProviderKind = "identity"
	HostProviderKindAuthorization       HostProviderKind = "authorization"
	HostProviderKindExternalCredentials HostProviderKind = "externalCredentials"
	HostProviderKindSecrets             HostProviderKind = "secrets"
	HostProviderKindTelemetry           HostProviderKind = "telemetry"
	HostProviderKindAudit               HostProviderKind = "audit"
	HostProviderKindIndexedDB           HostProviderKind = "indexeddb"
	HostProviderKindCache               HostProviderKind = "cache"
	HostProviderKindWorkflow            HostProviderKind = "workflow"
	HostProviderKindAgent               HostProviderKind = "agent"
	HostProviderKindRuntime             HostProviderKind = "runtime"
)

type ServerProvidersConfig struct {
	Identity            string `yaml:"identity,omitempty"`
	Authorization       string `yaml:"authorization,omitempty"`
	ExternalCredentials string `yaml:"externalCredentials,omitempty"`
	Secrets             string `yaml:"secrets,omitempty"`
	Telemetry           string `yaml:"telemetry,omitempty"`
	Audit               string `yaml:"audit,omitempty"`
	IndexedDB           string `yaml:"indexeddb,omitempty"`
}

// ProviderSource supports handwritten config in three forms via custom
// UnmarshalYAML:
//   - Builtin:  recognized host builtins such as source: "env" or "stdout"
//   - Metadata: source: "https://.../provider-release.yaml"  -> ProviderSource{metadataURL: "..."}
//   - GitHub:   source: {githubRelease: {repo, tag, asset}}  -> ProviderSource{GitHubRelease: ...}
//   - Git:      source: {git: {repo, ref, path}} -> ProviderSource{Git: ...}
//   - Registry: source: {registry: name} -> ProviderSource{Registry: "name"}
//   - Local:    source: {path} or source: "./manifest.yaml"  -> ProviderSource{Path: "..."}
//   - Local metadata: source: {path} or source: "./dist/provider-release.yaml"
//     -> ProviderSource{metadataPath: "..."}
type ProviderSource struct {
	Builtin             string                  `yaml:"-"`
	scalar              string                  `yaml:"-"`
	metadataURL         string                  `yaml:"-"`
	metadataPath        string                  `yaml:"-"`
	packageRepo         string                  `yaml:"-"`
	packageName         string                  `yaml:"-"`
	packageVersion      string                  `yaml:"-"`
	resolvedMetadataURL string                  `yaml:"-"`
	resolvedVersion     string                  `yaml:"-"`
	unsupported         string                  `yaml:"-"`
	GitHubRelease       *GitHubReleaseSourceDef `yaml:"githubRelease,omitempty"`
	Git                 *GitSourceDef           `yaml:"git,omitempty"`
	Registry            string                  `yaml:"registry,omitempty"`
	RegistryApp         string                  `yaml:"registryApp,omitempty"`
	Path                string                  `yaml:"path,omitempty"`
	Auth                *SourceAuthDef          `yaml:"auth,omitempty"`
}

type providerSourceYAML struct {
	URL           string                  `yaml:"url,omitempty"`
	Repo          string                  `yaml:"repo,omitempty"`
	Package       string                  `yaml:"package,omitempty"`
	Version       string                  `yaml:"version,omitempty"`
	GitHubRelease *GitHubReleaseSourceDef `yaml:"githubRelease,omitempty"`
	Git           *GitSourceDef           `yaml:"git,omitempty"`
	Registry      string                  `yaml:"registry,omitempty"`
	RegistryApp   string                  `yaml:"registryApp,omitempty"`
	Path          string                  `yaml:"path,omitempty"`
	Auth          *SourceAuthDef          `yaml:"auth,omitempty"`
}

type RouteAuthDef struct {
	Provider string `yaml:"provider,omitempty"`
}

type GitHubReleaseSourceDef struct {
	Repo  string `yaml:"repo,omitempty"`
	Tag   string `yaml:"tag,omitempty"`
	Asset string `yaml:"asset,omitempty"`
}

type GitSourceDef struct {
	Repo               string `yaml:"repo,omitempty"`
	Ref                string `yaml:"ref,omitempty"`
	Path               string `yaml:"path,omitempty"`
	ArtifactRepository string `yaml:"artifactRepository,omitempty"`
	Materialization    string `yaml:"materialization,omitempty"`
}

func (s *ProviderSource) UnmarshalYAML(value *yaml.Node) error {
	*s = ProviderSource{}
	if value.Kind == yaml.ScalarNode {
		scalar := strings.TrimSpace(value.Value)
		switch {
		case looksLikeMetadataURL(scalar):
			s.metadataURL = scalar
		case looksLikeUnsupportedScalarSource(scalar):
			s.unsupported = scalar
		default:
			s.scalar = scalar
		}
		return nil
	}
	if value.Kind == yaml.MappingNode {
		var raw providerSourceYAML
		if err := decodeYAMLNodeKnownFields(value, &raw); err != nil {
			return err
		}
		s.GitHubRelease = cloneGitHubReleaseSourceDef(raw.GitHubRelease)
		s.Git = cloneGitSourceDef(raw.Git)
		s.Registry = strings.TrimSpace(raw.Registry)
		s.RegistryApp = strings.TrimSpace(raw.RegistryApp)
		s.Path = strings.TrimSpace(raw.Path)
		s.metadataURL = strings.TrimSpace(raw.URL)
		s.packageRepo = strings.TrimSpace(raw.Repo)
		s.packageName = strings.TrimSpace(raw.Package)
		s.packageVersion = strings.TrimSpace(raw.Version)
		s.Auth = cloneSourceAuthDef(raw.Auth)
		return nil
	}
	var raw providerSourceYAML
	if err := decodeYAMLNodeKnownFields(value, &raw); err != nil {
		return err
	}
	s.GitHubRelease = cloneGitHubReleaseSourceDef(raw.GitHubRelease)
	s.Git = cloneGitSourceDef(raw.Git)
	s.Registry = strings.TrimSpace(raw.Registry)
	s.RegistryApp = strings.TrimSpace(raw.RegistryApp)
	s.Path = strings.TrimSpace(raw.Path)
	s.metadataURL = strings.TrimSpace(raw.URL)
	s.packageRepo = strings.TrimSpace(raw.Repo)
	s.packageName = strings.TrimSpace(raw.Package)
	s.packageVersion = strings.TrimSpace(raw.Version)
	s.Auth = cloneSourceAuthDef(raw.Auth)
	return nil
}

func (s ProviderSource) MarshalYAML() (any, error) {
	if s.Builtin != "" {
		return s.Builtin, nil
	}
	auth := cloneSourceAuthDef(s.Auth)
	if s.metadataURL != "" && s.Path == "" && s.metadataPath == "" {
		return providerSourceYAML{URL: s.metadataURL, Auth: auth}, nil
	}
	if s.packageName != "" && s.Path == "" && s.metadataPath == "" && s.metadataURL == "" && s.GitHubRelease == nil {
		return providerSourceYAML{
			Repo:    strings.TrimSpace(s.packageRepo),
			Package: strings.TrimSpace(s.packageName),
			Version: strings.TrimSpace(s.packageVersion),
			Auth:    auth,
		}, nil
	}
	if s.GitHubRelease != nil && s.Path == "" && s.metadataPath == "" {
		return providerSourceYAML{
			GitHubRelease: cloneGitHubReleaseSourceDef(s.GitHubRelease),
			Auth:          auth,
		}, nil
	}
	if s.Git != nil && s.Path == "" && s.metadataPath == "" && s.metadataURL == "" && s.packageName == "" && s.GitHubRelease == nil {
		return providerSourceYAML{
			Git:  cloneGitSourceDef(s.Git),
			Auth: auth,
		}, nil
	}
	if s.Registry != "" && s.Path == "" && s.metadataPath == "" && s.metadataURL == "" && s.packageName == "" && s.GitHubRelease == nil && s.Git == nil {
		return providerSourceYAML{Registry: strings.TrimSpace(s.Registry), RegistryApp: strings.TrimSpace(s.RegistryApp)}, nil
	}
	if s.scalar != "" && s.Path == "" && s.metadataPath == "" && auth == nil {
		return s.scalar, nil
	}
	if s.metadataPath != "" && s.Path == "" {
		return providerSourceYAML{Path: s.metadataPath, Auth: auth}, nil
	}
	return providerSourceYAML{
		URL:           s.metadataURL,
		Repo:          strings.TrimSpace(s.packageRepo),
		Package:       strings.TrimSpace(s.packageName),
		Version:       strings.TrimSpace(s.packageVersion),
		GitHubRelease: cloneGitHubReleaseSourceDef(s.GitHubRelease),
		Git:           cloneGitSourceDef(s.Git),
		Registry:      strings.TrimSpace(s.Registry),
		RegistryApp:   strings.TrimSpace(s.RegistryApp),
		Path:          s.Path,
		Auth:          auth,
	}, nil
}

func (s ProviderSource) IsBuiltin() bool       { return s.Builtin != "" }
func (s ProviderSource) IsMetadataURL() bool   { return s.metadataURL != "" }
func (s ProviderSource) IsGitHubRelease() bool { return s.GitHubRelease != nil }
func (s ProviderSource) IsGit() bool           { return s.Git != nil }
func (s ProviderSource) IsRegistry() bool      { return strings.TrimSpace(s.Registry) != "" }
func (s ProviderSource) RegistryAppName(runtimeApp string) string {
	if name := strings.TrimSpace(s.RegistryApp); name != "" {
		return name
	}
	return strings.TrimSpace(runtimeApp)
}
func (s ProviderSource) IsPackage() bool { return s.packageName != "" }
func (s ProviderSource) IsLocal() bool   { return s.Path != "" }
func (s ProviderSource) IsLocalMetadataPath() bool {
	return s.metadataPath != ""
}
func (s ProviderSource) MetadataURL() string              { return s.metadataURL }
func (s ProviderSource) MetadataPath() string             { return s.metadataPath }
func (s ProviderSource) PackageRepo() string              { return strings.TrimSpace(s.packageRepo) }
func (s ProviderSource) PackageAddress() string           { return strings.TrimSpace(s.packageName) }
func (s ProviderSource) PackageVersionConstraint() string { return strings.TrimSpace(s.packageVersion) }
func (s ProviderSource) ResolvedPackageMetadataURL() string {
	return strings.TrimSpace(s.resolvedMetadataURL)
}
func (s ProviderSource) ResolvedPackageVersion() string { return strings.TrimSpace(s.resolvedVersion) }
func (s *ProviderSource) SetResolvedPackage(metadataURL, version string) {
	if s == nil {
		return
	}
	s.resolvedMetadataURL = strings.TrimSpace(metadataURL)
	s.resolvedVersion = strings.TrimSpace(version)
}
func (s ProviderSource) GitHubReleaseSource() *GitHubReleaseSourceDef {
	return cloneGitHubReleaseSourceDef(s.GitHubRelease)
}
func (s ProviderSource) GitSource() *GitSourceDef {
	return cloneGitSourceDef(s.Git)
}
func (s ProviderSource) UnsupportedURL() string {
	return s.unsupported
}

func (s ProviderSource) GitHubReleaseLocation() string {
	if s.GitHubRelease == nil {
		return ""
	}
	return s.GitHubRelease.Location()
}

func (s ProviderSource) GitLocation() string {
	if s.Git == nil {
		return ""
	}
	return s.Git.Location()
}

func NewMetadataSource(rawURL string) ProviderSource {
	return ProviderSource{metadataURL: strings.TrimSpace(rawURL)}
}

func DefaultProviderMetadataURL(source, version string) string {
	rel := strings.TrimPrefix(strings.TrimSpace(source), DefaultProviderRepo+"/")
	return fmt.Sprintf("https://github.com/valon-technologies/gestalt-providers/releases/download/%s/v%s/provider-release.yaml", rel, strings.TrimSpace(version))
}

func DefaultLocalProviderManifestPath(providersDir, source string) string {
	return defaultLocalProviderPath(providersDir, source, "manifest.yaml")
}

func defaultLocalProviderMetadataPath(providersDir, source string) string {
	metadataPath := defaultLocalProviderPath(providersDir, source, "provider-release.yaml")
	if metadataPath == "" {
		return ""
	}
	if _, err := os.Stat(metadataPath); err == nil {
		return metadataPath
	}
	return ""
}

func defaultLocalProviderPath(providersDir, source, fileName string) string {
	providersDir = strings.TrimSpace(providersDir)
	if providersDir == "" {
		return ""
	}
	if trimmed, ok := strings.CutPrefix(strings.TrimSpace(source), DefaultProviderRepo+"/"); ok {
		source = trimmed
	}
	return filepath.Join(providersDir, filepath.FromSlash(source), fileName)
}

func DefaultProviderSource(source, version string) ProviderSource {
	if metadataPath := defaultLocalProviderMetadataPath(os.Getenv("GESTALT_PROVIDERS_DIR"), source); metadataPath != "" {
		return NewLocalReleaseMetadataSource(metadataPath)
	}
	return NewMetadataSource(DefaultProviderMetadataURL(source, version))
}

func NewLocalReleaseMetadataSource(rawPath string) ProviderSource {
	return ProviderSource{metadataPath: strings.TrimSpace(rawPath)}
}

func NewGitSource(src GitSourceDef) ProviderSource {
	return ProviderSource{Git: cloneGitSourceDef(&src)}
}

func cloneSourceAuthDef(src *SourceAuthDef) *SourceAuthDef {
	if src == nil {
		return nil
	}
	cloned := *src
	cloned.Token = strings.TrimSpace(cloned.Token)
	return &cloned
}

func cloneGitHubReleaseSourceDef(src *GitHubReleaseSourceDef) *GitHubReleaseSourceDef {
	if src == nil {
		return nil
	}
	cloned := *src
	cloned.Repo = strings.TrimSpace(cloned.Repo)
	cloned.Tag = strings.TrimSpace(cloned.Tag)
	cloned.Asset = strings.TrimSpace(cloned.Asset)
	return &cloned
}

func cloneGitSourceDef(src *GitSourceDef) *GitSourceDef {
	if src == nil {
		return nil
	}
	cloned := *src
	cloned.Repo = strings.TrimSpace(cloned.Repo)
	cloned.Ref = strings.TrimSpace(cloned.Ref)
	cloned.Path = strings.TrimSpace(cloned.Path)
	cloned.ArtifactRepository = strings.TrimSpace(cloned.ArtifactRepository)
	cloned.Materialization = strings.TrimSpace(cloned.Materialization)
	return &cloned
}

func (g GitHubReleaseSourceDef) Location() string {
	repo := strings.TrimSpace(g.Repo)
	tag := strings.TrimSpace(g.Tag)
	asset := strings.TrimSpace(g.Asset)
	if repo == "" || tag == "" || asset == "" {
		return ""
	}
	return (&url.URL{
		Scheme: "github-release",
		Host:   "github.com",
		Path:   "/" + repo,
		RawQuery: url.Values{
			"tag":   []string{tag},
			"asset": []string{asset},
		}.Encode(),
	}).String()
}

func (g GitSourceDef) Location() string {
	repo, ref, manifestPath := g.NormalizedLocationParts()
	if repo == "" || ref == "" || manifestPath == "" {
		return ""
	}
	return "git+" + repo + "@" + ref + "#" + manifestPath
}

// NormalizedLocationParts returns the canonical repo, ref, and manifest path used by Location.
func (g GitSourceDef) NormalizedLocationParts() (repo, ref, manifestPath string) {
	return normalizeGitLocationRepoURL(g.Repo),
		strings.ToLower(strings.TrimSpace(g.Ref)),
		normalizeGitLocationManifestPath(g.Path)
}

func normalizeGitLocationRepoURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if parsed, err := url.Parse(trimmed); err == nil && parsed.Scheme != "" {
		switch parsed.Scheme {
		case "http", "https":
			parsed.Scheme = strings.ToLower(parsed.Scheme)
			parsed.Host = strings.ToLower(parsed.Host)
			if strings.EqualFold(parsed.Host, "github.com") {
				parsed.Path = strings.TrimSuffix(parsed.Path, ".git") + ".git"
			}
			return parsed.String()
		}
	}
	return trimmed
}

func normalizeGitLocationManifestPath(raw string) string {
	return path.Clean(filepath.ToSlash(strings.TrimSpace(raw)))
}

// ProviderEntry is the universal configuration for any provider.
type ProviderEntry struct {
	Source  ProviderSource `yaml:"source"`
	Config  yaml.Node      `yaml:"config,omitempty"`
	Default bool           `yaml:"default,omitempty"`
	// Local forces this provider to build in-process locally even when
	// another entry names a remote gestaltd for delegation.
	Local bool `yaml:"local,omitempty"`
	// Remote names a server.remotes entry for forward delegation.
	Remote          string                                 `yaml:"remote,omitempty"`
	Env             map[string]string                      `yaml:"env,omitempty"`
	Egress          *ProviderEgressConfig                  `yaml:"egress,omitempty"`
	DisplayName     string                                 `yaml:"displayName,omitempty"`
	Description     string                                 `yaml:"description,omitempty"`
	IconFile        string                                 `yaml:"iconFile,omitempty"`
	DefaultHarness  string                                 `yaml:"defaultHarness,omitempty"`
	Harnesses       map[string]*ProviderEntryHarnessConfig `yaml:"harnesses,omitempty"`
	Lifecycle       *AgentProviderLifecycleConfig          `yaml:"lifecycle,omitempty"`
	RouteAuth       *RouteAuthDef                          `yaml:"-"`
	SecuritySchemes map[string]*HTTPSecurityScheme         `yaml:"securitySchemes,omitempty"`
	HTTP            map[string]*HTTPBinding                `yaml:"http,omitempty"`
	// AuthorizationPolicy binds this provider to a shared subject access policy.
	AuthorizationPolicy string `yaml:"authorizationPolicy,omitempty"`

	Connections       map[string]*ConnectionDef     `yaml:"connections,omitempty"`
	AllowedOperations map[string]*OperationOverride `yaml:"allowedOperations,omitempty"`
	IndexedDB         *IndexedDBBindingConfig       `yaml:"indexeddb,omitempty"`
	Cache             []string                      `yaml:"cache,omitempty"`
	S3                []string                      `yaml:"s3,omitempty"`
	Runtime           *RuntimePlacementConfig       `yaml:"runtime,omitempty"`
	Surfaces          *ProviderSurfaceOverrides     `yaml:"surfaces,omitempty"`
	MCP               bool                          `yaml:"mcp,omitempty"`
	// LegacyAccessConversion reads this app's legacy per-user allow-lists as
	// decisions relative to its current defaults, so operations the app adds
	// later turn on for users who saved before they existed. Off by default
	// because it raises call volume on operations that become default-on.
	LegacyAccessConversion bool `yaml:"legacyAccessConversion,omitempty"`

	// Runtime-resolved fields (populated during init/bootstrap, not from YAML)
	Command                    string                       `yaml:"-"`
	Args                       []string                     `yaml:"-"`
	ResolvedManifestPath       string                       `yaml:"-"`
	ResolvedManifest           *providermanifestv1.Manifest `yaml:"-"`
	ResolvedCatalog            *catalog.Catalog             `yaml:"-"`
	ResolvedCatalogAvailable   bool                         `yaml:"-"`
	ResolvedCatalogSessionOnly bool                         `yaml:"-"`
	StaticManifestUnavailable  bool                         `yaml:"-"`
	ResolvedIconFile           string                       `yaml:"-"`
	// DevActive is set when the provider has a local source and its manifest
	// declares run:. ResolvedDevWorkdir is the absolute cwd for the run command.
	DevActive          bool   `yaml:"-"`
	ResolvedDevWorkdir string `yaml:"-"`
	// RemotePreviewActive marks a local-source app whose provider runs on a
	// remote preview gestaltd while only role: ui run commands start locally.
	RemotePreviewActive bool                                  `yaml:"-"`
	HostBinary          string                                `yaml:"-"`
	ConnectionMode      providermanifestv1.ConnectionMode     `yaml:"-"`
	Auth                *ConnectionAuthDef                    `yaml:"-"`
	DefaultConnection   string                                `yaml:"-"`
	ConnectionParams    map[string]ConnectionParamDef         `yaml:"-"`
	Discovery           *providermanifestv1.ProviderDiscovery `yaml:"-"`
	ResolvedAssetRoot   string                                `yaml:"-"`
	Static              *AppStaticConfig                      `yaml:"static,omitempty"`
	ResolvedStaticRoot  string                                `yaml:"-"`
	// Runtime-resolved theme paths (populated during sync from static.theme or
	// ui config.theme, not from YAML).
	ResolvedThemeStylesheet string `yaml:"-"`
	ResolvedThemeAssetsDir  string `yaml:"-"`
	MCPToolPrefix           string `yaml:"-"`
}

// AppStaticConfig configures a packaged app's static bundle mount.
// TODO(hughhan1): static.theme is a deployer workaround and should not be supported long-term.
type AppStaticConfig struct {
	Mount         string         `yaml:"mount,omitempty"`
	Theme         *UIThemeConfig `yaml:"theme,omitempty"`
	Public        bool           `yaml:"public,omitempty"`
	CatalogHidden bool           `yaml:"catalogHidden,omitempty"`
	// OptimizeDelivery makes the browser cache hashed files under <mount>/assets/
	// and compresses text responses.
	OptimizeDelivery bool `yaml:"optimizeDelivery,omitempty"`
}

type providerEntryFields ProviderEntry

// ProviderEntryHarnessConfig describes a process harness that can start an
// agent provider outside gestaltd's hosted runtime.
type ProviderEntryHarnessConfig struct {
	Command          string                             `yaml:"command,omitempty"`
	Args             []string                           `yaml:"args,omitempty"`
	Env              map[string]string                  `yaml:"env,omitempty"`
	WorkingDirectory string                             `yaml:"workingDirectory,omitempty"`
	RequiredCommands []string                           `yaml:"requiredCommands,omitempty"`
	Install          *ProviderEntryHarnessInstallConfig `yaml:"install,omitempty"`
}

// ProviderEntryHarnessInstallConfig describes optional local install guidance
// for commands required by an agent harness.
type ProviderEntryHarnessInstallConfig struct {
	Instructions string                               `yaml:"instructions,omitempty"`
	Commands     []ProviderEntryHarnessInstallCommand `yaml:"commands,omitempty"`
}

type ProviderEntryHarnessInstallCommand struct {
	Description string            `yaml:"description,omitempty"`
	Command     string            `yaml:"command,omitempty"`
	Args        []string          `yaml:"args,omitempty"`
	Shell       string            `yaml:"shell,omitempty"`
	Env         map[string]string `yaml:"env,omitempty"`
}

type AgentProviderLifecycleConfig struct {
	SessionStart []AgentProviderSessionStartHookConfig `yaml:"sessionStart,omitempty"`
}

type AgentProviderSessionStartHookConfig struct {
	ID      string                                    `yaml:"id,omitempty"`
	Type    string                                    `yaml:"type,omitempty"`
	Command []string                                  `yaml:"command,omitempty"`
	CWD     string                                    `yaml:"cwd,omitempty"`
	Timeout string                                    `yaml:"timeout,omitempty"`
	Env     map[string]string                         `yaml:"env,omitempty"`
	Output  AgentProviderSessionStartHookOutputConfig `yaml:"output,omitempty"`
}

type AgentProviderSessionStartHookOutputConfig struct {
	AdditionalContext bool `yaml:"additionalContext,omitempty"`
	Metadata          bool `yaml:"metadata,omitempty"`
}

type providerEntryYAML struct {
	providerEntryFields `yaml:",inline"`
	Auth                *RouteAuthDef `yaml:"auth,omitempty"`
}

func (e *ProviderEntry) UnmarshalYAML(value *yaml.Node) error {
	normalized := cloneYAMLNode(value)
	if mappingValueNode(normalized, "execution") != nil {
		return fmt.Errorf("config validation: provider execution has been removed; use runtime instead")
	}
	var raw providerEntryYAML
	if err := decodeYAMLNodeKnownFields(normalized, &raw); err != nil {
		return err
	}
	decoded, err := raw.decode()
	if err != nil {
		return err
	}
	*e = decoded
	return nil
}

func (e ProviderEntry) MarshalYAML() (any, error) {
	return providerEntryYAML{
		providerEntryFields: providerEntryFieldsFromEntry(e),
		Auth:                cloneRouteAuthDef(e.RouteAuth),
	}, nil
}

type ProviderSurfaceOverrides struct {
	REST    *ProviderRESTSurfaceOverride    `yaml:"rest,omitempty"`
	OpenAPI *ProviderOpenAPISurfaceOverride `yaml:"openapi,omitempty"`
	GraphQL *ProviderGraphQLSurfaceOverride `yaml:"graphql,omitempty"`
	MCP     *ProviderMCPSurfaceOverride     `yaml:"mcp,omitempty"`
}

type HTTPSecurityScheme = providermanifestv1.HTTPSecurityScheme
type HTTPBinding = providermanifestv1.HTTPBinding

type IndexedDBBindingConfig struct {
	Provider     string   `yaml:"provider,omitempty"`
	DB           string   `yaml:"db,omitempty"`
	ObjectStores []string `yaml:"objectStores,omitempty"`
}

type ProviderEgressConfig struct {
	AllowedHosts []string `yaml:"allowedHosts,omitempty"`
}

type RuntimePlacementConfig struct {
	Provider      string                           `yaml:"provider,omitempty"`
	Template      string                           `yaml:"template,omitempty"`
	Image         string                           `yaml:"image,omitempty"`
	ImagePullAuth *RuntimePlacementImagePullAuth   `yaml:"imagePullAuth,omitempty"`
	Metadata      map[string]string                `yaml:"metadata,omitempty"`
	Pool          *RuntimePlacementPoolConfig      `yaml:"pool,omitempty"`
	Workspace     *RuntimePlacementWorkspaceConfig `yaml:"workspace,omitempty"`
}

type RuntimePlacementImagePullAuth struct {
	DockerConfigJSON string `yaml:"dockerConfigJson,omitempty"`
}

type RuntimePlacementWorkspaceConfig struct {
	PrepareTimeout string                              `yaml:"prepareTimeout,omitempty"`
	Git            *RuntimePlacementWorkspaceGitConfig `yaml:"git,omitempty"`
}

type RuntimePlacementWorkspaceGitConfig struct {
	AllowedRepositories []string `yaml:"allowedRepositories,omitempty"`
}

type RuntimePlacementPoolConfig struct {
	MinReadyInstances   int                           `yaml:"minReadyInstances,omitempty"`
	MaxReadyInstances   int                           `yaml:"maxReadyInstances,omitempty"`
	StartupTimeout      string                        `yaml:"startupTimeout,omitempty"`
	HealthCheckInterval string                        `yaml:"healthCheckInterval,omitempty"`
	RestartPolicy       RuntimePlacementRestartPolicy `yaml:"restartPolicy,omitempty"`
	DrainTimeout        string                        `yaml:"drainTimeout,omitempty"`
}

type RuntimePlacementRestartPolicy string

const (
	RuntimePlacementRestartPolicyAlways RuntimePlacementRestartPolicy = "always"
	RuntimePlacementRestartPolicyNever  RuntimePlacementRestartPolicy = "never"
)

type RuntimePlacementLifecyclePolicy struct {
	MinReadyInstances   int
	MaxReadyInstances   int
	StartupTimeout      time.Duration
	HealthCheckInterval time.Duration
	RestartPolicy       RuntimePlacementRestartPolicy
	DrainTimeout        time.Duration
}

func (c *RuntimePlacementConfig) LifecyclePolicyFieldsSet() bool {
	if c == nil {
		return false
	}
	return c.Pool != nil && c.Pool.lifecyclePolicyFieldsSet()
}

func (c *RuntimePlacementPoolConfig) lifecyclePolicyFieldsSet() bool {
	if c == nil {
		return false
	}
	return c.MinReadyInstances != 0 ||
		c.MaxReadyInstances != 0 ||
		strings.TrimSpace(c.StartupTimeout) != "" ||
		strings.TrimSpace(c.HealthCheckInterval) != "" ||
		strings.TrimSpace(string(c.RestartPolicy)) != "" ||
		strings.TrimSpace(c.DrainTimeout) != ""
}

func (c *RuntimePlacementConfig) LifecyclePolicy() (RuntimePlacementLifecyclePolicy, error) {
	if c == nil {
		return RuntimePlacementLifecyclePolicy{}, fmt.Errorf("runtime config is required")
	}
	lifecycle := c.lifecyclePolicyConfig()
	startupTimeout, err := ParseDuration(strings.TrimSpace(lifecycle.StartupTimeout))
	if err != nil {
		return RuntimePlacementLifecyclePolicy{}, fmt.Errorf("startupTimeout: %w", err)
	}
	healthCheckInterval, err := ParseDuration(strings.TrimSpace(lifecycle.HealthCheckInterval))
	if err != nil {
		return RuntimePlacementLifecyclePolicy{}, fmt.Errorf("healthCheckInterval: %w", err)
	}
	drainTimeout, err := ParseDuration(strings.TrimSpace(lifecycle.DrainTimeout))
	if err != nil {
		return RuntimePlacementLifecyclePolicy{}, fmt.Errorf("drainTimeout: %w", err)
	}
	return RuntimePlacementLifecyclePolicy{
		MinReadyInstances:   lifecycle.MinReadyInstances,
		MaxReadyInstances:   lifecycle.MaxReadyInstances,
		StartupTimeout:      startupTimeout,
		HealthCheckInterval: healthCheckInterval,
		RestartPolicy:       RuntimePlacementRestartPolicy(strings.TrimSpace(string(lifecycle.RestartPolicy))),
		DrainTimeout:        drainTimeout,
	}, nil
}

func (c *RuntimePlacementConfig) lifecyclePolicyConfig() RuntimePlacementPoolConfig {
	if c == nil {
		return RuntimePlacementPoolConfig{}
	}
	if c.Pool != nil {
		return *c.Pool
	}
	return RuntimePlacementPoolConfig{}
}

type WorkflowsConfig struct {
	Definitions map[string]WorkflowDefinitionConfig `yaml:"definitions,omitempty"`
}

type WorkflowDefinitionConfig struct {
	Provider string                              `yaml:"provider,omitempty"`
	Steps    []WorkflowStepConfig                `yaml:"steps,omitempty"`
	RunAs    string                              `yaml:"runAs,omitempty"`
	Paused   bool                                `yaml:"paused,omitempty"`
	On       map[string]WorkflowActivationConfig `yaml:"on,omitempty"`
}

type WorkflowActivationConfig struct {
	Schedule *WorkflowScheduleActivationConfig `yaml:"schedule,omitempty"`
	Event    *WorkflowEventActivationConfig    `yaml:"event,omitempty"`
	Input    WorkflowValueConfig               `yaml:"input,omitempty"`
	Paused   bool                              `yaml:"paused,omitempty"`
}

type WorkflowScheduleActivationConfig struct {
	Cron     string `yaml:"cron,omitempty"`
	Timezone string `yaml:"timezone,omitempty"`
}

type WorkflowEventActivationConfig struct {
	Type    string `yaml:"type,omitempty"`
	Source  string `yaml:"source,omitempty"`
	Subject string `yaml:"subject,omitempty"`
}

type WorkflowTargetConfig struct {
	Steps []WorkflowStepConfig `yaml:"steps,omitempty"`
}

type WorkflowStepConfig struct {
	ID       string                         `yaml:"id,omitempty"`
	Inputs   map[string]WorkflowValueConfig `yaml:"inputs,omitempty"`
	App      *WorkflowStepAppCallConfig     `yaml:"app,omitempty"`
	Agent    *WorkflowStepAgentConfig       `yaml:"agent,omitempty"`
	When     *WorkflowStepWhenConfig        `yaml:"when,omitempty"`
	Timeout  string                         `yaml:"timeout,omitempty"`
	Metadata map[string]any                 `yaml:"metadata,omitempty"`
}

type WorkflowStepAppCallConfig struct {
	Name           string                            `yaml:"name,omitempty"`
	Operation      string                            `yaml:"operation,omitempty"`
	Connection     string                            `yaml:"connection,omitempty"`
	Instance       string                            `yaml:"instance,omitempty"`
	CredentialMode providermanifestv1.ConnectionMode `yaml:"credentialMode,omitempty"`
	Input          WorkflowValueConfig               `yaml:"input,omitempty"`
}

type WorkflowStepAgentConfig struct {
	Provider     string                     `yaml:"provider,omitempty"`
	Model        string                     `yaml:"model,omitempty"`
	SessionKey   string                     `yaml:"sessionKey,omitempty"`
	Prompt       WorkflowTextConfig         `yaml:"prompt,omitempty"`
	Messages     []WorkflowAgentMessage     `yaml:"messages,omitempty"`
	Tools        []WorkflowAgentToolRef     `yaml:"tools,omitempty"`
	Output       *WorkflowAgentOutputConfig `yaml:"output,omitempty"`
	ModelOptions map[string]any             `yaml:"modelOptions,omitempty"`
}

type WorkflowAgentOutputConfig struct {
	Text       *WorkflowAgentTextOutputConfig       `yaml:"text,omitempty"`
	Structured *WorkflowAgentStructuredOutputConfig `yaml:"structured,omitempty"`
}

type WorkflowAgentTextOutputConfig struct{}

type WorkflowAgentStructuredOutputConfig struct {
	Schema map[string]any `yaml:"schema,omitempty"`
}

type WorkflowAgentMessage struct {
	Role     string             `yaml:"role,omitempty"`
	Text     WorkflowTextConfig `yaml:"text,omitempty"`
	Metadata map[string]any     `yaml:"metadata,omitempty"`
}

type WorkflowTextConfig struct {
	Template string `yaml:"template,omitempty"`
}

func (c *WorkflowTextConfig) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind == yaml.ScalarNode {
		c.Template = value.Value
		return nil
	}
	type workflowTextConfig WorkflowTextConfig
	var out workflowTextConfig
	if err := value.Decode(&out); err != nil {
		return err
	}
	*c = WorkflowTextConfig(out)
	return nil
}

type WorkflowStepWhenConfig struct {
	Value  WorkflowValueConfig `yaml:"value,omitempty"`
	Equals any                 `yaml:"equals,omitempty"`

	equalsSet bool
}

func (c WorkflowStepWhenConfig) EqualsSet() bool {
	return c.equalsSet
}

func (c *WorkflowStepWhenConfig) UnmarshalYAML(value *yaml.Node) error {
	type workflowStepWhenConfig struct {
		Value  WorkflowValueConfig `yaml:"value,omitempty"`
		Equals any                 `yaml:"equals,omitempty"`
	}
	var out workflowStepWhenConfig
	if err := value.Decode(&out); err != nil {
		return err
	}

	c.Value = out.Value
	c.Equals = out.Equals
	c.equalsSet = false
	if value.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(value.Content); i += 2 {
		if value.Content[i].Value == "equals" {
			c.equalsSet = true
			break
		}
	}
	return nil
}

type WorkflowValueConfig struct {
	Literal    any
	LiteralSet bool
	Object     map[string]WorkflowValueConfig
	Array      []WorkflowValueConfig
	Template   *WorkflowTextConfig
	Input      string
	Signal     string
	StepOutput *WorkflowStepOutputSourceConfig
	StepInput  *WorkflowStepInputSourceConfig
}

type WorkflowStepOutputSourceConfig struct {
	StepID string `yaml:"stepId,omitempty"`
	Path   string `yaml:"path,omitempty"`
}

type WorkflowStepInputSourceConfig struct {
	StepID string `yaml:"stepId,omitempty"`
	Path   string `yaml:"path,omitempty"`
}

func (c *WorkflowValueConfig) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.MappingNode:
		if len(value.Content) == 2 {
			key := value.Content[0].Value
			node := value.Content[1]
			switch key {
			case "literal":
				var out any
				if err := node.Decode(&out); err != nil {
					return err
				}
				c.Literal = out
				c.LiteralSet = true
				return nil
			case "object":
				var out map[string]WorkflowValueConfig
				if err := node.Decode(&out); err != nil {
					return err
				}
				c.Object = out
				return nil
			case "array":
				var out []WorkflowValueConfig
				if err := node.Decode(&out); err != nil {
					return err
				}
				c.Array = out
				return nil
			case "template":
				var out WorkflowTextConfig
				if err := node.Decode(&out); err != nil {
					return err
				}
				c.Template = &out
				return nil
			case "input":
				return workflowValuePathSource(node, &c.Input)
			case "signal":
				return workflowValuePathSource(node, &c.Signal)
			case "stepOutput":
				var out WorkflowStepOutputSourceConfig
				if err := node.Decode(&out); err != nil {
					return err
				}
				c.StepOutput = &out
				return nil
			case "stepInput":
				var out WorkflowStepInputSourceConfig
				if err := node.Decode(&out); err != nil {
					return err
				}
				c.StepInput = &out
				return nil
			}
		}
		var out map[string]WorkflowValueConfig
		if err := value.Decode(&out); err != nil {
			return err
		}
		c.Object = out
		return nil
	case yaml.SequenceNode:
		var out []WorkflowValueConfig
		if err := value.Decode(&out); err != nil {
			return err
		}
		c.Array = out
		return nil
	default:
		if value.Kind == yaml.ScalarNode && value.Tag == "!!str" {
			var out string
			if err := value.Decode(&out); err != nil {
				return err
			}
			*c = workflowValueConfigFromScalarString(out)
			return nil
		}
		var out any
		if err := value.Decode(&out); err != nil {
			return err
		}
		c.Literal = out
		c.LiteralSet = true
		return nil
	}
}

func workflowValueConfigFromScalarString(value string) WorkflowValueConfig {
	if !strings.Contains(value, "${{") {
		return WorkflowValueConfig{Literal: value, LiteralSet: true}
	}
	expressions, err := coreworkflow.TemplateExpressions(value)
	if err == nil && len(expressions) == 1 {
		if expr, ok := exactWorkflowTemplateExpression(value); ok {
			if compiled, ok := workflowValueConfigFromExpression(expr); ok {
				return compiled
			}
		}
	}
	return WorkflowValueConfig{Template: &WorkflowTextConfig{Template: value}}
}

func exactWorkflowTemplateExpression(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if !strings.HasPrefix(trimmed, "${{") {
		return "", false
	}
	end := strings.Index(trimmed[3:], "}}")
	if end < 0 {
		return "", false
	}
	exprEnd := 3 + end
	if strings.TrimSpace(trimmed[exprEnd+2:]) != "" {
		return "", false
	}
	return strings.TrimSpace(trimmed[3:exprEnd]), true
}

func workflowValueConfigFromExpression(expr string) (WorkflowValueConfig, bool) {
	expr = strings.TrimSpace(expr)
	switch {
	case strings.HasPrefix(expr, "input."):
		path := strings.TrimSpace(strings.TrimPrefix(expr, "input."))
		if path == "" {
			return WorkflowValueConfig{}, false
		}
		return WorkflowValueConfig{Input: path}, true
	case strings.HasPrefix(expr, "signal."):
		path := strings.TrimSpace(strings.TrimPrefix(expr, "signal."))
		if path == "" {
			return WorkflowValueConfig{}, false
		}
		return WorkflowValueConfig{Signal: path}, true
	case strings.HasPrefix(expr, "steps."):
		return workflowValueConfigFromStepExpression(strings.TrimPrefix(expr, "steps."))
	default:
		return WorkflowValueConfig{}, false
	}
}

func workflowValueConfigFromStepExpression(expr string) (WorkflowValueConfig, bool) {
	stepID, tail, ok := strings.Cut(expr, ".")
	stepID = strings.TrimSpace(stepID)
	if !ok || stepID == "" {
		return WorkflowValueConfig{}, false
	}
	switch {
	case tail == "outputs":
		return WorkflowValueConfig{StepOutput: &WorkflowStepOutputSourceConfig{StepID: stepID}}, true
	case strings.HasPrefix(tail, "outputs."):
		path := strings.TrimSpace(strings.TrimPrefix(tail, "outputs."))
		if path == "" {
			return WorkflowValueConfig{}, false
		}
		return WorkflowValueConfig{StepOutput: &WorkflowStepOutputSourceConfig{StepID: stepID, Path: path}}, true
	case tail == "inputs":
		return WorkflowValueConfig{StepInput: &WorkflowStepInputSourceConfig{StepID: stepID}}, true
	case strings.HasPrefix(tail, "inputs."):
		path := strings.TrimSpace(strings.TrimPrefix(tail, "inputs."))
		if path == "" {
			return WorkflowValueConfig{}, false
		}
		return WorkflowValueConfig{StepInput: &WorkflowStepInputSourceConfig{StepID: stepID, Path: path}}, true
	default:
		return WorkflowValueConfig{}, false
	}
}

func workflowValuePathSource(node *yaml.Node, target *string) error {
	var out string
	if err := node.Decode(&out); err != nil {
		return err
	}
	*target = out
	return nil
}

type WorkflowAgentToolRef struct {
	System         string `yaml:"system,omitempty"`
	App            string `yaml:"app,omitempty"`
	Operation      string `yaml:"operation,omitempty"`
	Connection     string `yaml:"connection,omitempty"`
	Instance       string `yaml:"instance,omitempty"`
	CredentialMode string `yaml:"credentialMode,omitempty"`
	Title          string `yaml:"title,omitempty"`
	Description    string `yaml:"description,omitempty"`
}

type WorkflowEventMatch struct {
	Type    string `yaml:"type,omitempty"`
	Source  string `yaml:"source,omitempty"`
	Subject string `yaml:"subject,omitempty"`
}

func (c *IndexedDBBindingConfig) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.ScalarNode:
		c.Provider = strings.TrimSpace(value.Value)
		return nil
	case yaml.SequenceNode:
		return fmt.Errorf("indexeddb must be a mapping or scalar provider name")
	default:
		type raw IndexedDBBindingConfig
		return decodeYAMLNodeKnownFields(value, (*raw)(c))
	}
}

type ProviderRESTSurfaceOverride struct {
	BaseURL string `yaml:"baseUrl,omitempty"`
}

type ProviderOpenAPISurfaceOverride struct {
	BaseURL string `yaml:"baseUrl,omitempty"`
}

type ProviderGraphQLSurfaceOverride struct {
	URL string `yaml:"url,omitempty"`
}

type ProviderMCPSurfaceOverride struct {
	URL string `yaml:"url,omitempty"`
}

// UIThemeConfig is the typed `theme` block of a ui mount's provider config.
// TODO(hughhan1): deployment theme overrides are a deployer workaround and should not be supported long-term.
type UIThemeConfig struct {
	Stylesheet string `yaml:"stylesheet,omitempty"`
	AssetsDir  string `yaml:"assetsDir,omitempty"`
}

// UIThemeConfigFromProviderConfig decodes the optional theme block of a ui
// mount's provider config node. Keys other than theme belong to the mounted
// provider's own config and are ignored here; keys inside theme are strict.
func UIThemeConfigFromProviderConfig(node yaml.Node) (*UIThemeConfig, error) {
	if node.Kind == 0 {
		return nil, nil
	}
	var raw struct {
		Theme yaml.Node `yaml:"theme"`
	}
	if err := node.Decode(&raw); err != nil {
		return nil, err
	}
	if raw.Theme.Kind == 0 || raw.Theme.Tag == "!!null" {
		return nil, nil
	}
	theme := &UIThemeConfig{}
	if err := decodeYAMLNodeKnownFields(&raw.Theme, theme); err != nil {
		return nil, fmt.Errorf("theme: %w", err)
	}
	return theme, nil
}

func (raw providerEntryYAML) decode() (ProviderEntry, error) {
	entry := raw.toProviderEntry()
	entry.RouteAuth = cloneRouteAuthDef(raw.Auth)
	normalizeProviderEntryAliases(&entry)
	return entry, nil
}

func decodeYAMLNodeKnownFields(node *yaml.Node, out any) error {
	data, err := yaml.Marshal(node)
	if err != nil {
		return fmt.Errorf("marshal yaml node: %w", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil && err != io.EOF {
		return err
	}
	return nil
}

func cloneYAMLNode(node *yaml.Node) *yaml.Node {
	if node == nil {
		return nil
	}
	cloned := *node
	if len(node.Content) > 0 {
		cloned.Content = make([]*yaml.Node, len(node.Content))
		for i, child := range node.Content {
			cloned.Content[i] = cloneYAMLNode(child)
		}
	}
	return &cloned
}

func cloneRouteAuthDef(src *RouteAuthDef) *RouteAuthDef {
	if src == nil {
		return nil
	}
	cloned := *src
	cloned.Provider = strings.TrimSpace(cloned.Provider)
	return &cloned
}

func (f providerEntryFields) toProviderEntry() ProviderEntry {
	return ProviderEntry(f)
}

func providerEntryFieldsFromEntry(e ProviderEntry) providerEntryFields {
	e.Egress = cloneProviderEgressConfig(e.Egress)
	e.Runtime = cloneRuntimePlacementConfig(e.Runtime)
	e.Harnesses = cloneProviderEntryHarnessConfigMap(e.Harnesses)
	e.Lifecycle = cloneAgentProviderLifecycleConfig(e.Lifecycle)
	normalizeProviderEntryAliases(&e)
	return providerEntryFields(e)
}

func cloneAgentProviderLifecycleConfig(src *AgentProviderLifecycleConfig) *AgentProviderLifecycleConfig {
	if src == nil {
		return nil
	}
	dst := &AgentProviderLifecycleConfig{
		SessionStart: make([]AgentProviderSessionStartHookConfig, len(src.SessionStart)),
	}
	for i := range src.SessionStart {
		dst.SessionStart[i] = cloneAgentProviderSessionStartHookConfig(src.SessionStart[i])
	}
	return dst
}

func cloneAgentProviderSessionStartHookConfig(src AgentProviderSessionStartHookConfig) AgentProviderSessionStartHookConfig {
	src.Command = slices.Clone(src.Command)
	src.Env = maps.Clone(src.Env)
	return src
}

func cloneProviderEntryHarnessConfigMap(src map[string]*ProviderEntryHarnessConfig) map[string]*ProviderEntryHarnessConfig {
	if src == nil {
		return nil
	}
	dst := make(map[string]*ProviderEntryHarnessConfig, len(src))
	for name, harness := range src {
		dst[name] = cloneProviderEntryHarnessConfig(harness)
	}
	return dst
}

func cloneProviderEntryHarnessConfig(src *ProviderEntryHarnessConfig) *ProviderEntryHarnessConfig {
	if src == nil {
		return nil
	}
	dst := *src
	dst.Args = slices.Clone(src.Args)
	dst.Env = maps.Clone(src.Env)
	dst.RequiredCommands = slices.Clone(src.RequiredCommands)
	dst.Install = cloneProviderEntryHarnessInstallConfig(src.Install)
	return &dst
}

func cloneProviderEntryHarnessInstallConfig(src *ProviderEntryHarnessInstallConfig) *ProviderEntryHarnessInstallConfig {
	if src == nil {
		return nil
	}
	dst := *src
	dst.Commands = slices.Clone(src.Commands)
	for i := range dst.Commands {
		dst.Commands[i].Args = slices.Clone(src.Commands[i].Args)
		dst.Commands[i].Env = maps.Clone(src.Commands[i].Env)
	}
	return &dst
}

func normalizeProviderEntryAliases(entry *ProviderEntry) {
	if entry == nil {
		return
	}
	if entry.Egress != nil {
		entry.Egress.AllowedHosts = trimStringSlice(entry.Egress.AllowedHosts)
	}
	normalizeAgentProviderLifecycle(entry.Lifecycle)
	entry.DefaultHarness = strings.TrimSpace(entry.DefaultHarness)
	for name, harness := range entry.Harnesses {
		trimmed := strings.TrimSpace(name)
		if trimmed != name {
			delete(entry.Harnesses, name)
			if trimmed != "" {
				entry.Harnesses[trimmed] = harness
			}
		}
		normalizeProviderEntryHarness(harness)
	}
}

func normalizeAgentProviderLifecycle(lifecycle *AgentProviderLifecycleConfig) {
	if lifecycle == nil {
		return
	}
	for i := range lifecycle.SessionStart {
		hook := &lifecycle.SessionStart[i]
		hook.ID = strings.TrimSpace(hook.ID)
		hook.Type = strings.TrimSpace(hook.Type)
		hook.CWD = strings.TrimSpace(hook.CWD)
		hook.Timeout = strings.TrimSpace(hook.Timeout)
		if len(hook.Command) > 0 {
			hook.Command[0] = strings.TrimSpace(hook.Command[0])
		}
		if hook.Env != nil {
			trimmed := make(map[string]string, len(hook.Env))
			for key, value := range hook.Env {
				trimmed[strings.TrimSpace(key)] = value
			}
			hook.Env = trimmed
		}
	}
}

func normalizeProviderEntryHarness(harness *ProviderEntryHarnessConfig) {
	if harness == nil {
		return
	}
	harness.Command = strings.TrimSpace(harness.Command)
	harness.WorkingDirectory = strings.TrimSpace(harness.WorkingDirectory)
	harness.RequiredCommands = trimStringSlice(harness.RequiredCommands)
	normalizeProviderEntryHarnessInstall(harness.Install)
}

func normalizeProviderEntryHarnessInstall(install *ProviderEntryHarnessInstallConfig) {
	if install == nil {
		return
	}
	install.Instructions = strings.TrimSpace(install.Instructions)
	out := install.Commands[:0]
	for _, command := range install.Commands {
		command.Description = strings.TrimSpace(command.Description)
		command.Command = strings.TrimSpace(command.Command)
		command.Shell = strings.TrimSpace(command.Shell)
		command.Args = trimStringSlice(command.Args)
		if command.Env != nil {
			env := make(map[string]string, len(command.Env))
			for key, value := range command.Env {
				key = strings.TrimSpace(key)
				if key != "" {
					env[key] = value
				}
			}
			command.Env = env
		}
		if command.Command != "" || command.Shell != "" {
			out = append(out, command)
		}
	}
	install.Commands = out
}

func trimStringSlice(values []string) []string {
	if values == nil {
		return nil
	}
	out := values[:0]
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (e *ProviderEntry) EffectiveAllowedHosts() []string {
	if e == nil {
		return nil
	}
	if e.Egress != nil {
		return slices.Clone(e.Egress.AllowedHosts)
	}
	return nil
}

func (e *ProviderEntry) UsesRuntimePlacement() bool {
	if e == nil {
		return false
	}
	return e.Runtime != nil
}

func (e *ProviderEntry) RuntimePlacementConfig() *RuntimePlacementConfig {
	if e == nil {
		return nil
	}
	return e.Runtime
}

func cloneProviderEgressConfig(src *ProviderEgressConfig) *ProviderEgressConfig {
	if src == nil {
		return nil
	}
	return &ProviderEgressConfig{AllowedHosts: slices.Clone(src.AllowedHosts)}
}

func cloneRuntimePlacementConfig(src *RuntimePlacementConfig) *RuntimePlacementConfig {
	if src == nil {
		return nil
	}
	return &RuntimePlacementConfig{
		Provider:      src.Provider,
		Template:      src.Template,
		Image:         src.Image,
		ImagePullAuth: cloneRuntimePlacementImagePullAuth(src.ImagePullAuth),
		Metadata:      maps.Clone(src.Metadata),
		Pool:          cloneRuntimePlacementPoolConfig(src.Pool),
		Workspace:     cloneRuntimePlacementWorkspaceConfig(src.Workspace),
	}
}

func cloneRuntimePlacementImagePullAuth(src *RuntimePlacementImagePullAuth) *RuntimePlacementImagePullAuth {
	if src == nil {
		return nil
	}
	return &RuntimePlacementImagePullAuth{
		DockerConfigJSON: src.DockerConfigJSON,
	}
}

func cloneRuntimePlacementPoolConfig(src *RuntimePlacementPoolConfig) *RuntimePlacementPoolConfig {
	if src == nil {
		return nil
	}
	return &RuntimePlacementPoolConfig{
		MinReadyInstances:   src.MinReadyInstances,
		MaxReadyInstances:   src.MaxReadyInstances,
		StartupTimeout:      src.StartupTimeout,
		HealthCheckInterval: src.HealthCheckInterval,
		RestartPolicy:       src.RestartPolicy,
		DrainTimeout:        src.DrainTimeout,
	}
}

func cloneRuntimePlacementWorkspaceConfig(src *RuntimePlacementWorkspaceConfig) *RuntimePlacementWorkspaceConfig {
	if src == nil {
		return nil
	}
	return &RuntimePlacementWorkspaceConfig{
		PrepareTimeout: src.PrepareTimeout,
		Git:            cloneRuntimePlacementWorkspaceGitConfig(src.Git),
	}
}

func cloneRuntimePlacementWorkspaceGitConfig(src *RuntimePlacementWorkspaceGitConfig) *RuntimePlacementWorkspaceGitConfig {
	if src == nil {
		return nil
	}
	return &RuntimePlacementWorkspaceGitConfig{
		AllowedRepositories: slices.Clone(src.AllowedRepositories),
	}
}

func cloneHTTPSecuritySchemes(src map[string]*HTTPSecurityScheme) map[string]*HTTPSecurityScheme {
	if src == nil {
		return nil
	}
	cloned := make(map[string]*HTTPSecurityScheme, len(src))
	for name, scheme := range src {
		if scheme == nil {
			cloned[name] = nil
			continue
		}
		copyScheme := *scheme
		copyScheme.Secret = cloneHTTPSecretRef(scheme.Secret)
		cloned[name] = &copyScheme
	}
	return cloned
}

func cloneHTTPSecretRef(src *providermanifestv1.HTTPSecretRef) *providermanifestv1.HTTPSecretRef {
	if src == nil {
		return nil
	}
	cloned := *src
	return &cloned
}

func cloneHTTPBindings(src map[string]*HTTPBinding) map[string]*HTTPBinding {
	if src == nil {
		return nil
	}
	cloned := make(map[string]*HTTPBinding, len(src))
	for name, binding := range src {
		if binding == nil {
			cloned[name] = nil
			continue
		}
		copyBinding := *binding
		copyBinding.RequestBody = cloneHTTPRequestBody(binding.RequestBody)
		cloned[name] = &copyBinding
	}
	return cloned
}

func cloneHTTPRequestBody(src *providermanifestv1.HTTPRequestBody) *providermanifestv1.HTTPRequestBody {
	if src == nil {
		return nil
	}
	cloned := *src
	if src.Content != nil {
		cloned.Content = make(map[string]*providermanifestv1.HTTPMediaType, len(src.Content))
		for mediaType, value := range src.Content {
			if value == nil {
				cloned.Content[mediaType] = nil
				continue
			}
			copyMediaType := *value
			cloned.Content[mediaType] = &copyMediaType
		}
	}
	return &cloned
}

func mergeHTTPSecurityScheme(base, override *HTTPSecurityScheme) *HTTPSecurityScheme {
	if base == nil {
		if override == nil {
			return nil
		}
		cloned := cloneHTTPSecuritySchemes(map[string]*HTTPSecurityScheme{"_": override})
		return cloned["_"]
	}
	if override == nil {
		cloned := cloneHTTPSecuritySchemes(map[string]*HTTPSecurityScheme{"_": base})
		return cloned["_"]
	}
	merged := *base
	if override.Type != "" {
		merged.Type = override.Type
	}
	if override.Description != "" {
		merged.Description = override.Description
	}
	if override.SignatureHeader != "" {
		merged.SignatureHeader = override.SignatureHeader
	}
	if override.SignaturePrefix != "" {
		merged.SignaturePrefix = override.SignaturePrefix
	}
	if override.PayloadTemplate != "" {
		merged.PayloadTemplate = override.PayloadTemplate
	}
	if override.TimestampHeader != "" {
		merged.TimestampHeader = override.TimestampHeader
	}
	if override.MaxAgeSeconds != 0 {
		merged.MaxAgeSeconds = override.MaxAgeSeconds
	}
	if override.Name != "" {
		merged.Name = override.Name
	}
	if override.In != "" {
		merged.In = override.In
	}
	if override.Scheme != "" {
		merged.Scheme = override.Scheme
	}
	if override.Secret != nil {
		merged.Secret = cloneHTTPSecretRef(override.Secret)
	}
	return &merged
}

func mergeHTTPBinding(base, override *HTTPBinding) *HTTPBinding {
	if base == nil {
		if override == nil {
			return nil
		}
		cloned := cloneHTTPBindings(map[string]*HTTPBinding{"_": override})
		return cloned["_"]
	}
	if override == nil {
		cloned := cloneHTTPBindings(map[string]*HTTPBinding{"_": base})
		return cloned["_"]
	}
	merged := *base
	if override.Path != "" {
		merged.Path = override.Path
	}
	if override.Method != "" {
		merged.Method = override.Method
	}
	if override.CredentialMode != "" {
		merged.CredentialMode = override.CredentialMode
	}
	if override.Security != "" {
		merged.Security = override.Security
	}
	if override.Streaming {
		merged.Streaming = true
	}
	if override.Target != "" {
		merged.Target = override.Target
	}
	if override.RequestBody != nil {
		if merged.RequestBody == nil {
			merged.RequestBody = cloneHTTPRequestBody(override.RequestBody)
		} else {
			requestBody := *merged.RequestBody
			if override.RequestBody.Required {
				requestBody.Required = true
			}
			if override.RequestBody.Content != nil {
				requestBody.Content = cloneHTTPRequestBody(override.RequestBody).Content
			}
			merged.RequestBody = &requestBody
		}
	}
	return &merged
}

func (e *ProviderEntry) HasMetadataSource() bool {
	return e != nil && (e.Source.IsMetadataURL() || e.Source.IsGitHubRelease() || e.Source.IsPackage())
}

func (e *ProviderEntry) HasReleaseMetadataSource() bool {
	return e != nil && (e.Source.IsMetadataURL() || e.Source.IsGitHubRelease() || e.Source.IsLocalMetadataPath() || e.Source.IsPackage())
}

func (e *ProviderEntry) HasRemoteSource() bool {
	return e != nil && (e.Source.IsMetadataURL() || e.Source.IsGitHubRelease() || e.Source.IsPackage() || e.Source.IsGit())
}

func (e *ProviderEntry) HasRemoteReleaseSource() bool {
	return e != nil && (e.Source.IsMetadataURL() || e.Source.IsGitHubRelease() || e.Source.IsPackage())
}

func (e *ProviderEntry) HasLocalSource() bool {
	return e != nil && e.Source.IsLocal()
}

func (e *ProviderEntry) HasLocalReleaseSource() bool {
	return e != nil && e.Source.IsLocalMetadataPath()
}

func (e *ProviderEntry) HasGitSource() bool {
	return e != nil && e.Source.IsGit()
}

// SourceTreeURL is the GitHub website tree for this app's checkout identity.
// Empty when the app has no GitHub git source.
func (e *ProviderEntry) SourceTreeURL() string {
	if e == nil || !e.HasGitSource() {
		return ""
	}
	git := e.Source.GitSource()
	if git == nil {
		return ""
	}
	return git.TreeURL()
}

func (e *ProviderEntry) SourceMetadataURL() string {
	if e == nil {
		return ""
	}
	if e.Source.IsPackage() {
		return e.Source.ResolvedPackageMetadataURL()
	}
	return e.Source.MetadataURL()
}

func (e *ProviderEntry) SourceRemoteLocation() string {
	if e == nil {
		return ""
	}
	if e.Source.IsMetadataURL() {
		return e.Source.MetadataURL()
	}
	if e.Source.IsGitHubRelease() {
		return e.Source.GitHubReleaseLocation()
	}
	if e.Source.IsPackage() {
		return e.Source.ResolvedPackageMetadataURL()
	}
	if e.Source.IsGit() {
		return e.Source.GitLocation()
	}
	return ""
}

func (e *ProviderEntry) SourceReleaseLocation() string {
	if e == nil {
		return ""
	}
	if e.Source.IsMetadataURL() {
		return e.Source.MetadataURL()
	}
	if e.Source.IsGitHubRelease() {
		return e.Source.GitHubReleaseLocation()
	}
	if e.Source.IsLocalMetadataPath() {
		return e.Source.MetadataPath()
	}
	if e.Source.IsPackage() {
		return e.Source.ResolvedPackageMetadataURL()
	}
	if e.Source.IsGit() {
		return e.Source.GitLocation()
	}
	return ""
}

func (e *ProviderEntry) SourcePath() string {
	if e.Source.IsLocal() {
		return e.Source.Path
	}
	return ""
}

func (e *ProviderEntry) SourceReleasePath() string {
	if e.Source.IsLocalMetadataPath() {
		return e.Source.MetadataPath()
	}
	return ""
}

func (e *ProviderEntry) HasResolvedManifest() bool {
	return e != nil && e.ResolvedManifest != nil
}

// ApplyResolvedManifestMetadata fills the display name, description, and
// icon that config leaves unset from the resolved manifest. Config values win.
func (e *ProviderEntry) ApplyResolvedManifestMetadata() {
	if e == nil {
		return
	}
	if manifest := e.ResolvedManifest; manifest != nil {
		e.DisplayName = cmp.Or(e.DisplayName, manifest.DisplayName)
		e.Description = cmp.Or(e.Description, manifest.Description)
	}
	e.IconFile = cmp.Or(e.IconFile, e.ResolvedIconFile)
}

func (e *ProviderEntry) ManifestSpec() *providermanifestv1.Spec {
	if e == nil || e.ResolvedManifest == nil {
		return nil
	}
	return e.ResolvedManifest.Spec
}

func (e *ProviderEntry) EffectiveAllowedOperations() map[string]*OperationOverride {
	if e == nil {
		return nil
	}
	if e.AllowedOperations != nil {
		return e.AllowedOperations
	}
	if spec := e.ManifestSpec(); spec != nil {
		return operationexposure.FromManifestAllowed(spec.AllowedOperations)
	}
	return nil
}

func (e *ProviderEntry) EffectiveHTTPSecuritySchemes() map[string]*HTTPSecurityScheme {
	var merged map[string]*HTTPSecurityScheme
	if spec := e.ManifestSpec(); spec != nil && spec.SecuritySchemes != nil {
		merged = cloneHTTPSecuritySchemes(spec.SecuritySchemes)
	}
	if e == nil || e.SecuritySchemes == nil {
		return merged
	}
	if merged == nil {
		merged = map[string]*HTTPSecurityScheme{}
	}
	for name, scheme := range e.SecuritySchemes {
		if scheme == nil {
			merged[name] = nil
			continue
		}
		merged[name] = mergeHTTPSecurityScheme(merged[name], scheme)
	}
	return merged
}

func (e *ProviderEntry) EffectiveHTTPBindings() map[string]*HTTPBinding {
	var merged map[string]*HTTPBinding
	if spec := e.ManifestSpec(); spec != nil && spec.HTTP != nil {
		merged = cloneHTTPBindings(spec.HTTP)
	}
	if e == nil || e.HTTP == nil {
		return merged
	}
	if merged == nil {
		merged = map[string]*HTTPBinding{}
	}
	for name, binding := range e.HTTP {
		if binding == nil {
			merged[name] = nil
			continue
		}
		merged[name] = mergeHTTPBinding(merged[name], binding)
	}
	return merged
}

func (e *ProviderEntry) DeclaresMCP() bool {
	if e == nil {
		return false
	}
	if e.MCP {
		return true
	}
	spec := e.ManifestSpec()
	if spec == nil {
		return false
	}
	return spec.MCP
}

func (e *ProviderEntry) HasMCPSurface() bool {
	if e == nil {
		return false
	}
	if ProviderSurfaceURLOverride(e, SpecSurfaceMCP) != "" {
		return true
	}
	return ManifestProviderSurfaceURL(e.ManifestSpec(), SpecSurfaceMCP) != ""
}

func (e *ProviderEntry) ExposesMCP() bool {
	return e.DeclaresMCP() || e.HasMCPSurface()
}

func (e *ProviderEntry) IncludeRESTInMCP() bool {
	return e.DeclaresMCP()
}

type SourceAuthDef struct {
	Token string `yaml:"token"`
}

type EgressConfig struct {
	DefaultAction string `yaml:"defaultAction"`
}

type AuthorizationConfig struct {
	Models        map[string]AuthorizationModelDef          `yaml:"models,omitempty"`
	Relationships []AuthorizationRelationshipDef            `yaml:"relationships,omitempty"`
	ResourceTypes map[string]AuthorizationResourcePolicyDef `yaml:"resourceTypes,omitempty"`
	SeedFile      string                                    `yaml:"seedFile,omitempty"`
}

type AuthorizationModelDef struct {
	ResourceTypes map[string]AuthorizationResourceTypeDef `yaml:"resourceTypes,omitempty"`
	Source        AuthorizationSourceMetadataDef          `yaml:"source,omitempty"`
}

type AuthorizationResourceTypeDef struct {
	DefaultRole string                                `yaml:"defaultRole,omitempty"`
	Relations   map[string]AuthorizationRelationDef   `yaml:"relations,omitempty"`
	Actions     map[string]AuthorizationActionDef     `yaml:"actions,omitempty"`
	Dynamic     AuthorizationResourceDynamicPolicyDef `yaml:"dynamic,omitempty"`
	Source      AuthorizationSourceMetadataDef        `yaml:"source,omitempty"`
}

type AuthorizationRelationDef struct {
	SubjectTypes   []string                        `yaml:"subjectTypes,omitempty"`
	AllowedTargets []AuthorizationAllowedTargetDef `yaml:"allowedTargets,omitempty"`
	Source         AuthorizationSourceMetadataDef  `yaml:"source,omitempty"`
}

type AuthorizationActionDef struct {
	Relations []string                       `yaml:"relations,omitempty"`
	Source    AuthorizationSourceMetadataDef `yaml:"source,omitempty"`
}

type AuthorizationAllowedTargetDef struct {
	SubjectType  string                            `yaml:"subjectType,omitempty"`
	ResourceType string                            `yaml:"resourceType,omitempty"`
	SubjectSet   *AuthorizationSubjectSetTargetDef `yaml:"subjectSet,omitempty"`
}

type AuthorizationSubjectSetTargetDef struct {
	ResourceType string `yaml:"resourceType,omitempty"`
	Relation     string `yaml:"relation,omitempty"`
}

type AuthorizationRelationshipDef struct {
	Subject    AuthorizationSubjectDef            `yaml:"subject,omitempty"`
	Target     AuthorizationRelationshipTargetDef `yaml:"target,omitempty"`
	Relation   string                             `yaml:"relation,omitempty"`
	Resource   AuthorizationResourceDef           `yaml:"resource,omitempty"`
	Source     AuthorizationSourceMetadataDef     `yaml:"source,omitempty"`
	Properties map[string]string                  `yaml:"properties,omitempty"`
}

type AuthorizationSubjectDef struct {
	Type       string            `yaml:"type,omitempty"`
	ID         string            `yaml:"id,omitempty"`
	Email      string            `yaml:"email,omitempty"`
	Properties map[string]string `yaml:"properties,omitempty"`
}

type AuthorizationResourceDef struct {
	Type       string            `yaml:"type,omitempty"`
	ID         string            `yaml:"id,omitempty"`
	Properties map[string]string `yaml:"properties,omitempty"`
}

// ServerSCIMConfig is the in-memory SCIM service configuration shape. It is
// no longer YAML-configurable; runtime storage owns persisted clients.
type ServerSCIMConfig struct {
	Clients map[string]SCIMClientConfig `json:"clients,omitempty"`
}

type SCIMClientConfig struct {
	Credentials              []SCIMCredentialConfig   `json:"credentials,omitempty"`
	AuthoritativeUserDomains []string                 `json:"authoritativeUserDomains,omitempty"`
	ActiveUserRelationships  []SCIMRelationshipConfig `json:"activeUserRelationships,omitempty"`
}

type SCIMCredentialConfig struct {
	ID          string `json:"id"`
	BearerToken string `json:"bearerToken,omitempty"`
}

type SCIMRelationshipConfig struct {
	Relation string                   `json:"relation"`
	Resource AuthorizationResourceDef `json:"resource"`
}

type AuthorizationRelationshipTargetDef struct {
	Subject    *AuthorizationSubjectDef    `yaml:"subject,omitempty"`
	Resource   *AuthorizationResourceDef   `yaml:"resource,omitempty"`
	SubjectSet *AuthorizationSubjectSetDef `yaml:"subjectSet,omitempty"`
}

type AuthorizationSubjectSetDef struct {
	Resource AuthorizationResourceDef `yaml:"resource,omitempty"`
	Relation string                   `yaml:"relation,omitempty"`
}

type AuthorizationSourceMetadataDef struct {
	Layer     string `yaml:"layer,omitempty"`
	ID        string `yaml:"id,omitempty"`
	OwnerKind string `yaml:"ownerKind,omitempty"`
	OwnerID   string `yaml:"ownerId,omitempty"`
}

type AuthorizationResourcePolicyDef struct {
	Dynamic AuthorizationResourceDynamicPolicyDef `yaml:"dynamic,omitempty"`
}

type AuthorizationResourceDynamicPolicyDef struct {
	AllowAdditionalRelationships bool `yaml:"allowAdditionalRelationships,omitempty"`
}

type ListenerConfig struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
}

type ManagementListenerConfig struct {
	ListenerConfig `yaml:",inline"`
	BaseURL        string `yaml:"baseUrl,omitempty"`
}

type AdminConfig struct {
	AuthorizationPolicy string   `yaml:"authorizationPolicy,omitempty"`
	AuthorizationAction string   `yaml:"authorizationAction,omitempty"`
	AllowedRoles        []string `yaml:"allowedRoles,omitempty"`
}

// UserLookupConfig gates resolving other people's identities (turning a subject
// ID into an email on an admin surface) on an explicit employee operator role.
// It is deliberately separate from any app's admin policy: app-scoped
// administration alone must not permit user enumeration. Leaving it unset uses
// the built-in operator resource and relation whenever authorization is
// configured.
type UserLookupConfig struct {
	AuthorizationPolicy string   `yaml:"authorizationPolicy,omitempty"`
	AllowedRoles        []string `yaml:"allowedRoles,omitempty"`
}

// ManagedSecretsConfig configures encryption for secrets written through
// `gestaltd secrets create|rotate` and the managed-secrets admin API.
type ManagedSecretsConfig struct {
	// KMSKey is the Cloud KMS crypto key resource name used to encrypt managed
	// secret values, e.g. projects/P/locations/L/keyRings/R/cryptoKeys/K. It
	// must be the same key the relationaldb secrets provider is configured with
	// (its `kmsKey`), because that provider decrypts what gestaltd encrypts.
	// Unset disables managed secret writes (the admin API returns 503).
	KMSKey string `yaml:"kmsKey,omitempty"`
}

type ServerConfig struct {
	Public         ListenerConfig           `yaml:"public"`
	Management     ManagementListenerConfig `yaml:"management"`
	BaseURL        string                   `yaml:"baseUrl"`
	EncryptionKey  string                   `yaml:"encryptionKey"`
	ArtifactsDir   string                   `yaml:"artifactsDir"`
	Remote         string                   `yaml:"remote,omitempty" json:"remote,omitempty"`
	RemoteToken    string                   `yaml:"remoteToken,omitempty" json:"remoteToken,omitempty"`
	Remotes        map[string]*RemoteConfig `yaml:"remotes,omitempty"`
	Providers      ServerProvidersConfig    `yaml:"providers,omitempty"`
	Agent          ServerAgentConfig        `yaml:"agent,omitempty"`
	Runtime        ServerRuntimeConfig      `yaml:"runtime,omitempty"`
	Egress         EgressConfig             `yaml:"egress,omitempty"`
	Admin          AdminConfig              `yaml:"admin,omitempty"`
	UserLookup     UserLookupConfig         `yaml:"userLookup,omitempty"`
	ManagedSecrets ManagedSecretsConfig     `yaml:"managedSecrets,omitempty"`
	AppRegistry    ServerAppRegistryConfig  `yaml:"appRegistry,omitempty"`
	AutoActivate   *bool                    `yaml:"autoActivate,omitempty"`
	// PromoteSharedStateOnActivate gates whether POST /activate may promote
	// shared gestaltd source-version and rollout coordination state. When
	// false, /activate only prepares local providers; POST /promote performs
	// shared promotion explicitly. When unset, /activate keeps promoting shared
	// state for backward compatibility.
	PromoteSharedStateOnActivate *bool `yaml:"promoteSharedStateOnActivate,omitempty"`
	// RejectSharedStatePromotion rejects POST /promote and POST /promote/registry
	// before any registry or Temporal side effects. Use with
	// promoteSharedStateOnActivate: false to fence all shared promotion writers
	// while keeping local /activate preparation available.
	RejectSharedStatePromotion *bool `yaml:"rejectSharedStatePromotion,omitempty"`
	// AuthorizationStateApply gates whether server startup is allowed to
	// overwrite active authorization provider state. When unset, the
	// GESTALTD_AUTHORIZATION_STATE_APPLY environment variable is consulted;
	// when neither is set/true, startup only computes and logs the
	// authorization state it would have applied. This keeps no-traffic
	// candidates from mutating shared authorization state by default.
	AuthorizationStateApply *bool `yaml:"authorizationStateApply,omitempty"`
	// UIReadiness gates startup admission on local mounted-UI qualification and
	// exposes instance-scoped fleet readiness reports for Plan 11 milestone 2.
	UIReadiness *UIReadinessConfig `yaml:"uiReadiness,omitempty"`
	// SessionPrincipalCacheTTL caches the principal resolved from a browser
	// session cookie, per instance, for this long (for example "30s"). A page
	// load sends many authenticated requests with the same cookie, and each
	// otherwise resolves the session through the identity provider. A session
	// that ends keeps resolving on an instance until its entry expires. Bearer
	// and API tokens are never cached. Unset or "0" disables the cache.
	SessionPrincipalCacheTTL string `yaml:"sessionPrincipalCacheTtl,omitempty"`
	// RuntimeSCIMWritesEnabled opts this deployment into runtime SCIM writes.
	// It is safe only where a single writer replica serves admin API traffic;
	// other replicas still converge by polling the shared stores.
	RuntimeSCIMWritesEnabled bool `yaml:"runtimeScimWritesEnabled,omitempty"`
	// Dev is set programmatically when gestaltd is launched via the dev
	// subcommand. It gates CLI config resolution and reverse-tunnel startup.
	Dev bool `yaml:"-"`
	// RemotePreviewServe is set when gestaltd serve runs with --remote-preview.
	RemotePreviewServe bool `yaml:"-"`
}

// SessionPrincipalCacheTTLDuration parses SessionPrincipalCacheTTL. Unset
// returns zero, which disables the cache.
func (s ServerConfig) SessionPrincipalCacheTTLDuration() (time.Duration, error) {
	raw := strings.TrimSpace(s.SessionPrincipalCacheTTL)
	if raw == "" {
		return 0, nil
	}
	ttl, err := ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("server.sessionPrincipalCacheTtl: %w", err)
	}
	if ttl < 0 {
		return 0, fmt.Errorf("server.sessionPrincipalCacheTtl must not be negative, got %q", raw)
	}
	return ttl, nil
}

// UIReadinessConfig controls local UI qualification for startup admission and
// fleet readiness reporting.
type UIReadinessConfig struct {
	Enabled          *bool    `yaml:"enabled,omitempty"`
	ReleaseID        string   `yaml:"releaseId,omitempty"`
	ProbeBearerToken string   `yaml:"probeBearerToken,omitempty"`
	ExtraProbePaths  []string `yaml:"extraProbePaths,omitempty"`
	RecheckInterval  string   `yaml:"recheckInterval,omitempty"`
}

func (c UIReadinessConfig) RecheckIntervalDuration() (time.Duration, error) {
	raw := strings.TrimSpace(c.RecheckInterval)
	if raw == "" {
		return 0, nil
	}
	return time.ParseDuration(raw)
}

// TODO(app-registry-step-9): Remove this temporary rollout configuration after step 9 is complete.
type ServerAppRegistryConfig struct {
	// RestartDelay is empty in production for no intentional outage. Early
	// rollout environments may set a duration such as "1m" for observation.
	RestartDelay string `yaml:"restartDelay,omitempty"`
	// MaxReconcileAttempts bounds failed convergence attempts per app/version.
	// Omission defaults to DefaultAppRegistryMaxReconcileAttempts.
	MaxReconcileAttempts    int                        `yaml:"maxReconcileAttempts,omitempty"`
	CatalogPollInterval     string                     `yaml:"catalogPollInterval,omitempty"`
	AutoDeployPollInterval  string                     `yaml:"autoDeployPollInterval,omitempty"`
	HeartbeatInterval       string                     `yaml:"heartbeatInterval,omitempty"`
	HeartbeatTTL            string                     `yaml:"heartbeatTtl,omitempty"`
	HealthyStabilityWindow  string                     `yaml:"healthyStabilityWindow,omitempty"`
	HeartbeatRetention      string                     `yaml:"heartbeatRetention,omitempty"`
	RolloutMode             AppRegistryRolloutMode     `yaml:"rolloutMode,omitempty"`
	Publish                 AppRegistryPublishSettings `yaml:"publish,omitempty"`
	maxReconcileAttemptsSet bool                       `yaml:"-"`
}

// AppRegistryPublishSettings configures authenticated app-admin stateless publishing.
type AppRegistryPublishSettings struct {
	Enabled           bool     `yaml:"enabled,omitempty"`
	WritableRegistry  string   `yaml:"writableRegistry,omitempty"`
	UploadURLTTL      string   `yaml:"uploadURLTTL,omitempty"`
	MaxArtifacts      int      `yaml:"maxArtifacts,omitempty"`
	MaxArtifactBytes  int64    `yaml:"maxArtifactBytes,omitempty"`
	RequiredPlatforms []string `yaml:"requiredPlatforms,omitempty"`
	AllowedApps       []string `yaml:"allowedApps,omitempty"`
}

func (c AppRegistryPublishSettings) AllowedAppSet() map[string]struct{} {
	if len(c.AllowedApps) == 0 {
		return nil
	}
	allowed := make(map[string]struct{}, len(c.AllowedApps))
	for _, app := range c.AllowedApps {
		app = strings.TrimSpace(app)
		if app == "" {
			continue
		}
		allowed[app] = struct{}{}
	}
	if len(allowed) == 0 {
		return nil
	}
	return allowed
}

func (c AppRegistryPublishSettings) AllowsApp(app string) bool {
	allowed := c.AllowedAppSet()
	if len(allowed) == 0 {
		return false
	}
	_, ok := allowed[strings.TrimSpace(app)]
	return ok
}

func (c AppRegistryPublishSettings) PublishLimits() (AppRegistryPublishLimits, error) {
	limits := AppRegistryPublishLimits{
		MaxArtifacts:      c.MaxArtifacts,
		MaxArtifactBytes:  c.MaxArtifactBytes,
		RequiredPlatforms: append([]string(nil), c.RequiredPlatforms...),
	}
	if ttl := c.UploadURLTTL; ttl != "" {
		duration, err := ParseDuration(ttl)
		if err != nil {
			return AppRegistryPublishLimits{}, err
		}
		limits.UploadURLTTL = duration
	}
	return limits, nil
}

type AppRegistryPublishLimits struct {
	UploadURLTTL      time.Duration
	MaxArtifacts      int
	MaxArtifactBytes  int64
	RequiredPlatforms []string
}

const DefaultAppRegistryMaxReconcileAttempts = 3
const DefaultAppRegistryCatalogPollInterval = time.Minute
const DefaultAppRegistryAutoDeployPollInterval = time.Minute
const DefaultAppRegistryHeartbeatInterval = 15 * time.Second
const DefaultAppRegistryHeartbeatTTL = 45 * time.Second
const DefaultAppRegistryHealthyStabilityWindow = 60 * time.Second
const DefaultAppRegistryHeartbeatRetention = 24 * time.Hour

type AppRegistryRolloutMode string

const (
	AppRegistryRolloutModeEnrollment AppRegistryRolloutMode = "enrollment"
	AppRegistryRolloutModeHeartbeat  AppRegistryRolloutMode = "heartbeat"
)

func (c ServerAppRegistryConfig) AutoDeployPollIntervalDuration() (time.Duration, error) {
	raw := strings.TrimSpace(c.AutoDeployPollInterval)
	if raw == "" {
		return DefaultAppRegistryAutoDeployPollInterval, nil
	}
	return ParseDuration(raw)
}

func (c ServerAppRegistryConfig) CatalogPollIntervalDuration() (time.Duration, error) {
	return appRegistryDuration(c.CatalogPollInterval, DefaultAppRegistryCatalogPollInterval)
}

func (c ServerAppRegistryConfig) HeartbeatIntervalDuration() (time.Duration, error) {
	return appRegistryDuration(c.HeartbeatInterval, DefaultAppRegistryHeartbeatInterval)
}

func (c ServerAppRegistryConfig) HeartbeatTTLDuration() (time.Duration, error) {
	return appRegistryDuration(c.HeartbeatTTL, DefaultAppRegistryHeartbeatTTL)
}

func (c ServerAppRegistryConfig) HealthyStabilityWindowDuration() (time.Duration, error) {
	return appRegistryDuration(c.HealthyStabilityWindow, DefaultAppRegistryHealthyStabilityWindow)
}

func (c ServerAppRegistryConfig) HeartbeatRetentionDuration() (time.Duration, error) {
	return appRegistryDuration(c.HeartbeatRetention, DefaultAppRegistryHeartbeatRetention)
}

func appRegistryDuration(raw string, defaultValue time.Duration) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultValue, nil
	}
	return ParseDuration(raw)
}

type serverAppRegistryConfigFields ServerAppRegistryConfig

func (c *ServerAppRegistryConfig) UnmarshalYAML(value *yaml.Node) error {
	var decoded serverAppRegistryConfigFields
	if err := decodeYAMLNodeKnownFields(value, &decoded); err != nil {
		return err
	}
	*c = ServerAppRegistryConfig(decoded)
	c.maxReconcileAttemptsSet = mappingValueNode(value, "maxReconcileAttempts") != nil
	return nil
}

type ServerAgentConfig struct{}

type ServerRuntimeConfig struct {
	DefaultProvider string `yaml:"defaultProvider,omitempty"`
	RelayBaseURL    string `yaml:"relayBaseUrl,omitempty"`
}

type serverRuntimeConfigFields ServerRuntimeConfig

func (s *ServerRuntimeConfig) UnmarshalYAML(value *yaml.Node) error {
	if mappingValueNode(value, "defaultHostedProvider") != nil {
		return fmt.Errorf("config validation: server.runtime.defaultHostedProvider has been removed; use server.runtime.defaultProvider")
	}
	var decoded serverRuntimeConfigFields
	if err := decodeYAMLNodeKnownFields(value, &decoded); err != nil {
		return err
	}
	*s = ServerRuntimeConfig(decoded)
	return nil
}

func (s ServerConfig) PublicListener() ListenerConfig {
	port := s.Public.Port
	if port == 0 {
		port = 8080
	}
	return ListenerConfig{
		Host: s.Public.Host,
		Port: port,
	}
}

func (s ServerConfig) PublicAddr() string {
	listener := s.PublicListener()
	return net.JoinHostPort(listener.Host, strconv.Itoa(listener.Port))
}

func (s ServerConfig) ManagementListener() (ListenerConfig, bool) {
	if s.Management.Port == 0 {
		return ListenerConfig{}, false
	}
	return s.Management.ListenerConfig, true
}

func (s ServerConfig) ManagementAddr() string {
	listener, ok := s.ManagementListener()
	if !ok {
		return ""
	}
	return net.JoinHostPort(listener.Host, strconv.Itoa(listener.Port))
}

func (s ServerConfig) ManagementBaseURL() string {
	return strings.TrimRight(strings.TrimSpace(s.Management.BaseURL), "/")
}

// ConnectionDef owns authentication and connection parameters for a named
// connection.
type ConnectionDef struct {
	Ref               string                                `yaml:"ref,omitempty"`
	DisplayName       string                                `yaml:"displayName,omitempty"`
	Mode              providermanifestv1.ConnectionMode     `yaml:"mode"`
	Exposure          string                                `yaml:"exposure,omitempty"`
	Auth              ConnectionAuthDef                     `yaml:"auth"`
	ConnectionParams  map[string]ConnectionParamDef         `yaml:"params"`
	CredentialRefresh *CredentialRefreshDef                 `yaml:"credentialRefresh,omitempty"`
	Discovery         *providermanifestv1.ProviderDiscovery `yaml:"-"`
	ConnectionID      string                                `yaml:"-"`
	BindingResolved   bool                                  `yaml:"-"`
}

type CredentialRefreshDef = providermanifestv1.CredentialRefreshConfig

type ConnectionAuthDef struct {
	Type                 providermanifestv1.AuthType `yaml:"type"`
	Token                string                      `yaml:"token"`
	GrantType            string                      `yaml:"grantType"`
	RefreshToken         string                      `yaml:"refreshToken"`
	AuthorizationURL     string                      `yaml:"authorizationUrl"`
	TokenURL             string                      `yaml:"tokenUrl"`
	ClientID             string                      `yaml:"clientId"`
	ClientSecret         string                      `yaml:"clientSecret"`
	RedirectURL          string                      `yaml:"redirectUrl"`
	ClientAuth           string                      `yaml:"clientAuth"`
	TokenExchange        string                      `yaml:"tokenExchange"`
	TokenPrefix          string                      `yaml:"tokenPrefix"`
	Scopes               []string                    `yaml:"scopes"`
	ScopeParam           string                      `yaml:"scopeParam"`
	ScopeSeparator       string                      `yaml:"scopeSeparator"`
	PKCE                 bool                        `yaml:"pkce"`
	AuthorizationParams  map[string]string           `yaml:"authorizationParams"`
	TokenParams          map[string]string           `yaml:"tokenParams"`
	RefreshParams        map[string]string           `yaml:"refreshParams"`
	AcceptHeader         string                      `yaml:"acceptHeader"`
	AccessTokenPath      string                      `yaml:"accessTokenPath"`
	TokenMetadata        []string                    `yaml:"tokenMetadata"`
	TokenExchangeDrivers []TokenExchangeDriverDef    `yaml:"tokenExchangeDrivers"`
	Credentials          []CredentialFieldDef        `yaml:"credentials"`
	AuthMapping          *AuthMappingDef             `yaml:"authMapping"`
}

type CredentialFieldDef = providermanifestv1.CredentialField
type TokenExchangeDriverDef = providermanifestv1.TokenExchangeDriver
type AuthMappingDef = providermanifestv1.AuthMapping
type BasicAuthMappingDef = providermanifestv1.BasicAuthMapping
type AuthValueDef = providermanifestv1.AuthValue
type AuthValueFromDef = providermanifestv1.AuthValueFrom
type CredentialFieldRefDef = providermanifestv1.CredentialFieldRef

type ConnectionParamDef = providermanifestv1.ProviderConnectionParam

// ResolveConnectionAlias maps the user-facing "app" alias to the
// internal AppConnectionName. All other names pass through unchanged.
func ResolveConnectionAlias(name string) string {
	return core.ResolveConnectionAlias(name)
}

func MergeConnectionAuth(dst *ConnectionAuthDef, src ConnectionAuthDef) {
	if dst == nil {
		return
	}
	if src.Type != "" && dst.Type != "" && src.Type != dst.Type {
		*dst = ConnectionAuthDef{}
	}
	setString := func(dst *string, src string) {
		if src != "" {
			*dst = src
		}
	}
	if src.Type != "" {
		dst.Type = src.Type
	}
	setString(&dst.Token, src.Token)
	setString(&dst.GrantType, src.GrantType)
	setString(&dst.RefreshToken, src.RefreshToken)
	setString(&dst.AuthorizationURL, src.AuthorizationURL)
	setString(&dst.TokenURL, src.TokenURL)
	setString(&dst.ClientID, src.ClientID)
	setString(&dst.ClientSecret, src.ClientSecret)
	setString(&dst.RedirectURL, src.RedirectURL)
	setString(&dst.ClientAuth, src.ClientAuth)
	setString(&dst.TokenExchange, src.TokenExchange)
	setString(&dst.TokenPrefix, src.TokenPrefix)
	if src.Scopes != nil {
		dst.Scopes = src.Scopes
	}
	setString(&dst.ScopeParam, src.ScopeParam)
	setString(&dst.ScopeSeparator, src.ScopeSeparator)
	if src.PKCE {
		dst.PKCE = true
	}
	if src.AuthorizationParams != nil {
		dst.AuthorizationParams = src.AuthorizationParams
	}
	if src.TokenParams != nil {
		dst.TokenParams = src.TokenParams
	}
	if src.RefreshParams != nil {
		dst.RefreshParams = src.RefreshParams
	}
	setString(&dst.AcceptHeader, src.AcceptHeader)
	setString(&dst.AccessTokenPath, src.AccessTokenPath)
	if src.TokenMetadata != nil {
		dst.TokenMetadata = src.TokenMetadata
	}
	if src.TokenExchangeDrivers != nil {
		dst.TokenExchangeDrivers = slices.Clone(src.TokenExchangeDrivers)
	}
	if src.Credentials != nil {
		if len(src.Credentials) == 0 {
			dst.Credentials = nil
		} else {
			dst.Credentials = mergeCredentialFields(dst.Credentials, src.Credentials)
		}
	}
	if src.AuthMapping != nil {
		dst.AuthMapping = src.AuthMapping
	}
}

func mergeCredentialFields(base, override []CredentialFieldDef) []CredentialFieldDef {
	if len(base) == 0 {
		return append([]CredentialFieldDef(nil), override...)
	}

	merged := append([]CredentialFieldDef(nil), base...)
	indexByName := make(map[string]int, len(merged))
	for i, field := range merged {
		if field.Name != "" {
			indexByName[field.Name] = i
		}
	}

	for _, field := range override {
		if idx, ok := indexByName[field.Name]; ok {
			mergeCredentialField(&merged[idx], field)
			continue
		}
		merged = append(merged, field)
		if field.Name != "" {
			indexByName[field.Name] = len(merged) - 1
		}
	}

	return merged
}

func mergeCredentialField(dst *CredentialFieldDef, src CredentialFieldDef) {
	if dst == nil {
		return
	}
	if dst.Name == "" {
		dst.Name = src.Name
	}
	if src.Label != "" {
		dst.Label = src.Label
	}
	if src.Description != "" {
		dst.Description = src.Description
	}
}

func MergeConnectionDef(dst *ConnectionDef, src *ConnectionDef) {
	if dst == nil || src == nil {
		return
	}
	if src.Ref != "" {
		dst.Ref = src.Ref
	}
	if src.DisplayName != "" {
		dst.DisplayName = src.DisplayName
	}
	if src.Mode != "" {
		dst.Mode = src.Mode
	}
	if src.Exposure != "" {
		dst.Exposure = src.Exposure
	}
	MergeConnectionAuth(&dst.Auth, src.Auth)
	if len(src.ConnectionParams) > 0 {
		dst.ConnectionParams = maps.Clone(src.ConnectionParams)
	}
	if src.CredentialRefresh != nil {
		dst.CredentialRefresh = cloneCredentialRefreshDef(src.CredentialRefresh)
	}
	if src.Discovery != nil {
		dst.Discovery = src.Discovery
	}
	if src.ConnectionID != "" {
		dst.ConnectionID = src.ConnectionID
	}
	if src.BindingResolved {
		dst.BindingResolved = true
	}
}

func ManifestAuthToConnectionAuthDef(auth *providermanifestv1.ProviderAuth) ConnectionAuthDef {
	if auth == nil {
		return ConnectionAuthDef{}
	}
	out := ConnectionAuthDef{
		Type:                 auth.Type,
		AuthorizationURL:     auth.AuthorizationURL,
		TokenURL:             auth.TokenURL,
		ClientID:             auth.ClientID,
		ClientSecret:         auth.ClientSecret,
		ClientAuth:           auth.ClientAuth,
		TokenExchange:        auth.TokenExchange,
		TokenPrefix:          auth.TokenPrefix,
		Scopes:               slices.Clone(auth.Scopes),
		ScopeParam:           auth.ScopeParam,
		ScopeSeparator:       auth.ScopeSeparator,
		PKCE:                 auth.PKCE,
		AuthorizationParams:  maps.Clone(auth.AuthorizationParams),
		TokenParams:          maps.Clone(auth.TokenParams),
		RefreshParams:        maps.Clone(auth.RefreshParams),
		AcceptHeader:         auth.AcceptHeader,
		AccessTokenPath:      auth.AccessTokenPath,
		TokenMetadata:        slices.Clone(auth.TokenMetadata),
		TokenExchangeDrivers: slices.Clone(auth.TokenExchangeDrivers),
		Credentials:          slices.Clone(auth.Credentials),
		AuthMapping:          CloneAuthMapping(auth.AuthMapping),
	}
	return out
}

func CloneAuthMapping(src *AuthMappingDef) *AuthMappingDef {
	if src == nil {
		return nil
	}
	dst := &AuthMappingDef{}
	if len(src.Headers) > 0 {
		dst.Headers = make(map[string]AuthValueDef, len(src.Headers))
		for name, value := range src.Headers {
			dst.Headers[name] = cloneAuthValue(value)
		}
	}
	if src.Basic != nil {
		dst.Basic = &BasicAuthMappingDef{
			Username: cloneAuthValue(src.Basic.Username),
			Password: cloneAuthValue(src.Basic.Password),
		}
	}
	return dst
}

func cloneAuthValue(src AuthValueDef) AuthValueDef {
	dst := AuthValueDef{Value: src.Value}
	if src.ValueFrom != nil && src.ValueFrom.CredentialFieldRef != nil {
		dst.ValueFrom = &AuthValueFromDef{
			CredentialFieldRef: &CredentialFieldRefDef{Name: src.ValueFrom.CredentialFieldRef.Name},
		}
	}
	return dst
}

// OperationOverride holds deployer-owned allowed-operation metadata from config.
type OperationOverride = operationexposure.OperationOverride

func Load(path string) (*Config, error) {
	return LoadPaths([]string{path})
}

func LoadPaths(paths []string) (*Config, error) {
	return loadWithLookupPaths(paths, os.LookupEnv, false)
}

func LoadWithLookup(path string, lookup func(string) (string, bool)) (*Config, error) {
	return LoadWithLookupPaths([]string{path}, lookup)
}

func LoadWithLookupPaths(paths []string, lookup func(string) (string, bool)) (*Config, error) {
	return loadWithLookupPaths(paths, lookup, false)
}

func LoadAllowMissingEnv(path string) (*Config, error) {
	return LoadAllowMissingEnvPaths([]string{path})
}

func LoadAllowMissingEnvPaths(paths []string) (*Config, error) {
	return loadWithLookupPaths(paths, os.LookupEnv, true)
}

// LoadPartialAllowMissingEnvPaths loads config for commands that inspect a
// local subset of a larger deployment config. It preserves shape
// normalization, defaults, and relative path resolution, but skips full
// structural validation so unrelated deployment-only entries with missing
// local env vars do not block the caller.
func LoadPartialAllowMissingEnvPaths(paths []string) (*Config, error) {
	return loadWithLookupPathsValidation(paths, os.LookupEnv, true, false)
}

// LoadPartialPreserveMissingEnvPaths is like LoadPartialAllowMissingEnvPaths,
// but preserves unresolved environment placeholders so callers can project a
// local subset first, then reject missing env only in the retained config.
func LoadPartialPreserveMissingEnvPaths(paths []string) (*Config, error) {
	return loadWithLookupPathsMode(paths, os.LookupEnv, envMissingPreserve, "", false, false, false)
}

func ValidateNoMissingEnvRefs(cfg *Config) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshaling config YAML: %w", err)
	}
	if _, firstMissing, err := expandEnvVariables(string(data), os.LookupEnv, true); err != nil {
		return err
	} else if firstMissing != "" {
		return fmt.Errorf("expanding config environment variables: environment variable %q not set; use ${%s:-} to allow an empty default", firstMissing, firstMissing)
	}
	return nil
}

// ValidateSelectedAgentHarnessEnvPaths fails if the selected agent harness
// references missing environment variables.
func ValidateSelectedAgentHarnessEnvPaths(paths []string, providerName string, harnessName string) error {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return nil
	}
	harnessName = strings.TrimSpace(harnessName)
	missingEnvSentinelContext, err := newMissingEnvSentinelPrefix()
	if err != nil {
		return err
	}
	root, err := loadMergedConfigRoot(paths, os.LookupEnv, envMissingSentinel, missingEnvSentinelContext)
	if err != nil {
		return err
	}
	providers := mappingValueNode(&root, "providers")
	agentProviders := mappingValueNode(providers, "agent")
	entry := mappingValueNode(agentProviders, providerName)
	harness := selectedAgentHarnessNode(entry, harnessName)
	if harness == nil {
		return nil
	}
	if firstMissing := firstMissingEnvSentinel(harness, missingEnvSentinelContext); firstMissing != "" {
		return fmt.Errorf("expanding providers.agent.%s harness environment variables: environment variable %q not set; use ${%s:-} to allow an empty default", providerName, firstMissing, firstMissing)
	}
	return nil
}

func selectedAgentHarnessNode(entry *yaml.Node, harnessName string) *yaml.Node {
	if entry == nil {
		return nil
	}
	harnessName = strings.TrimSpace(harnessName)
	if harnessName == "" {
		if defaultHarness := mappingValueNode(entry, "defaultHarness"); defaultHarness != nil && defaultHarness.Kind == yaml.ScalarNode {
			harnessName = strings.TrimSpace(defaultHarness.Value)
		}
	}
	harnesses := mappingValueNode(entry, "harnesses")
	if harnessName == "" && harnesses != nil {
		if defaultHarness := mappingValueNode(harnesses, DefaultAgentHarnessName); defaultHarness != nil {
			return defaultHarness
		}
		if len(harnesses.Content) == 2 {
			return harnesses.Content[1]
		}
	}
	if harnessName != "" && harnesses != nil {
		if harness := mappingValueNode(harnesses, harnessName); harness != nil {
			return harness
		}
	}
	return nil
}

func normalizeConfigShape(cfg *Config) error {
	return normalizeConfigShapeForPartialLoad(cfg)
}

func normalizeConfigShapeForPartialLoad(cfg *Config) error {
	normalizeProviderSourceShapes(cfg)
	normalizeProviderEntries(cfg)
	normalizeServerRuntimeConfig(cfg)
	if err := normalizeAuthorizationConfig(cfg); err != nil {
		return err
	}
	if err := normalizeAdminConfig(cfg); err != nil {
		return err
	}
	if err := normalizeUserLookupConfig(cfg); err != nil {
		return err
	}
	return nil
}

func normalizeServerRuntimeConfig(cfg *Config) {
	if cfg == nil {
		return
	}
	cfg.Server.Runtime.DefaultProvider = strings.TrimSpace(cfg.Server.Runtime.DefaultProvider)
}

func normalizeProviderEntries(cfg *Config) {
	if cfg == nil {
		return
	}
	for _, entry := range cfg.Apps {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Providers.Identity {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Providers.Authorization {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Providers.ExternalCredentials {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Providers.Secrets {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Providers.Telemetry {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Providers.Audit {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Providers.IndexedDB {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Providers.Cache {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Providers.S3 {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Providers.Workflow {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Providers.Agent {
		normalizeProviderEntryAliases(entry)
	}
	for _, entry := range cfg.Runtime.Providers {
		if entry != nil {
			normalizeProviderEntryAliases(&entry.ProviderEntry)
		}
	}
}

func OverlayRemoteAppConfig(path string, cfg *Config) error {
	return OverlayRemoteAppConfigPaths([]string{path}, cfg)
}

func OverlayRemotePluginConfig(path string, cfg *Config) error {
	return OverlayRemoteAppConfig(path, cfg)
}

func OverlayRemoteAppConfigPaths(paths []string, cfg *Config) error {
	root, err := loadMergedConfigRoot(paths, os.LookupEnv, envMissingPreserve, "")
	if err != nil {
		return err
	}
	doc := documentValueNode(&root)
	providersNode := mappingValueNode(documentValueNode(&root), "providers")
	appsNode := mappingValueNode(doc, "apps")
	for name, entry := range cfg.Apps {
		if entry == nil || !entry.HasRemoteSource() {
			continue
		}
		if err := overlayRemoteEntryConfigNode(mappingValueNode(appsNode, name), entry, "app "+strconv.Quote(name)); err != nil {
			return err
		}
	}
	for _, collection := range []struct {
		kind    HostProviderKind
		entries map[string]*ProviderEntry
	}{
		{HostProviderKindIdentity, cfg.Providers.Identity},
		{HostProviderKindAuthorization, cfg.Providers.Authorization},
		{HostProviderKindExternalCredentials, cfg.Providers.ExternalCredentials},
		{HostProviderKindSecrets, cfg.Providers.Secrets},
		{HostProviderKindTelemetry, cfg.Providers.Telemetry},
		{HostProviderKindAudit, cfg.Providers.Audit},
		{HostProviderKindIndexedDB, cfg.Providers.IndexedDB},
		{HostProviderKindCache, cfg.Providers.Cache},
		{HostProviderKindWorkflow, cfg.Providers.Workflow},
		{HostProviderKindAgent, cfg.Providers.Agent},
	} {
		kindNode := mappingValueNode(providersNode, string(collection.kind))
		for name, entry := range collection.entries {
			if entry == nil || !entry.HasRemoteSource() {
				continue
			}
			subject := fmt.Sprintf("%s %q", collection.kind, name)
			if err := overlayRemoteEntryConfigNode(mappingValueNode(kindNode, name), entry, subject); err != nil {
				return err
			}
		}
	}
	s3Node := mappingValueNode(providersNode, "s3")
	for name, entry := range cfg.Providers.S3 {
		if entry == nil || !entry.HasRemoteSource() {
			continue
		}
		if err := overlayRemoteEntryConfigNode(mappingValueNode(s3Node, name), entry, "s3 "+strconv.Quote(name)); err != nil {
			return err
		}
	}
	return nil
}

func OverlayRemotePluginConfigPaths(paths []string, cfg *Config) error {
	return OverlayRemoteAppConfigPaths(paths, cfg)
}

type envMissingMode int

const (
	envMissingBlank envMissingMode = iota
	envMissingSentinel
	envMissingPreserve
)

func overlayRemoteEntryConfigNode(raw *yaml.Node, entry *ProviderEntry, subject string) error {
	if entry == nil || !entry.HasRemoteSource() || raw == nil {
		return nil
	}
	configNode := mappingValueNode(raw, "config")
	if configNode == nil || configNode.Kind == 0 {
		return nil
	}
	node, err := overlayEnvIntoNode(*configNode, os.LookupEnv, true)
	if err != nil {
		return fmt.Errorf("expanding managed provider config for %s: %w", subject, err)
	}
	allowSecretRefs := !strings.HasPrefix(subject, "secrets ")
	if err := NormalizeOpaqueSecretRefs(&node, allowSecretRefs); err != nil {
		return err
	}
	entry.Config = node
	return nil
}

func documentValueNode(node *yaml.Node) *yaml.Node {
	if node == nil {
		return nil
	}
	if node.Kind == yaml.DocumentNode && len(node.Content) == 1 {
		return node.Content[0]
	}
	return node
}

func mappingValueNode(node *yaml.Node, key string) *yaml.Node {
	node = documentValueNode(node)
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func normalizeConfigRoot(root *yaml.Node) error {
	doc := documentValueNode(root)
	if doc == nil || doc.Kind == 0 {
		return nil
	}
	if doc.Kind != yaml.MappingNode {
		return fmt.Errorf("parsing config YAML: expected mapping document")
	}
	return nil
}

func loadWithLookupPaths(paths []string, lookup func(string) (string, bool), allowMissing bool) (*Config, error) {
	return loadWithLookupPathsValidation(paths, lookup, allowMissing, true)
}

func loadWithLookupPathsValidation(paths []string, lookup func(string) (string, bool), allowMissing bool, validate bool) (*Config, error) {
	mode := envMissingBlank
	missingEnvSentinelContext := ""
	rejectMissing := false
	if !allowMissing {
		mode = envMissingSentinel
		rejectMissing = true
		var err error
		missingEnvSentinelContext, err = newMissingEnvSentinelPrefix()
		if err != nil {
			return nil, err
		}
	}

	return loadWithLookupPathsMode(paths, lookup, mode, missingEnvSentinelContext, rejectMissing, true, validate)
}

func loadWithLookupPathsMode(paths []string, lookup func(string) (string, bool), mode envMissingMode, missingEnvSentinelContext string, rejectMissing bool, canonicalize bool, validate bool) (*Config, error) {
	root, err := loadMergedConfigRoot(paths, lookup, mode, missingEnvSentinelContext)
	if err != nil {
		return nil, err
	}
	if err := NormalizeConfigSecretRefs(&root); err != nil {
		return nil, err
	}
	if rejectMissing {
		firstMissing := firstMissingEnvSentinel(&root, missingEnvSentinelContext)
		if firstMissing != "" {
			return nil, fmt.Errorf("expanding config environment variables: environment variable %q not set; use ${%s:-} to allow an empty default", firstMissing, firstMissing)
		}
	}
	if mode == envMissingSentinel {
		restoreMissingEnvSentinelsInNode(&root, missingEnvSentinelContext)
	}
	return loadConfigFromRoot(paths, root, canonicalize, validate)
}

func loadConfigFromRoot(paths []string, root yaml.Node, canonicalize bool, validate bool) (*Config, error) {
	if err := rejectLegacyProvidersUIKey(&root); err != nil {
		return nil, err
	}
	normalized, err := yaml.Marshal(documentValueNode(&root))
	if err != nil {
		return nil, fmt.Errorf("marshaling normalized config YAML: %w", err)
	}
	normalizedInput := string(normalized)

	var cfg Config
	dec := yaml.NewDecoder(strings.NewReader(normalizedInput))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && err != io.EOF {
		return nil, fmt.Errorf("parsing config YAML: %w", err)
	}

	if canonicalize {
		if err := CanonicalizeStructure(&cfg); err != nil {
			return nil, err
		}
	} else {
		if err := normalizeConfigShapeForPartialLoad(&cfg); err != nil {
			return nil, err
		}
	}
	applyDefaults(&cfg)
	resolveBaseURL(&cfg)
	resolveRelativePaths(primaryConfigPath(paths), &cfg)

	if validate {
		if err := ValidateCanonicalStructure(&cfg); err != nil {
			return nil, err
		}
	}

	return &cfg, nil
}

func rejectLegacyProvidersUIKey(root *yaml.Node) error {
	doc := documentValueNode(root)
	if doc == nil {
		return nil
	}
	providers := mappingValueNode(doc, "providers")
	if providers == nil {
		return nil
	}
	if mappingValueNode(providers, "ui") != nil {
		return fmt.Errorf("parsing config YAML: providers.ui is no longer supported; migrate each entry to apps.<name>.static")
	}
	return nil
}

func primaryConfigPath(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}

func loadMergedConfigRoot(paths []string, lookup func(string) (string, bool), mode envMissingMode, sentinelPrefix string) (yaml.Node, error) {
	if len(paths) == 0 {
		return yaml.Node{}, fmt.Errorf("reading config file: no config files provided")
	}

	roots := make([]yaml.Node, len(paths))
	for i, path := range paths {
		root, err := loadValidatedConfigRoot(path, lookup, mode, sentinelPrefix)
		if err != nil {
			return yaml.Node{}, err
		}
		roots[i] = root
	}

	var merged any
	for i, path := range paths {
		value, err := loadConfigValue(path, roots[i])
		if err != nil {
			return yaml.Node{}, err
		}
		merged = mergeConfigValues(merged, value)
	}

	if merged == nil {
		return yaml.Node{}, nil
	}

	data, err := yaml.Marshal(merged)
	if err != nil {
		return yaml.Node{}, fmt.Errorf("marshaling merged config YAML: %w", err)
	}

	var root yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	if err := dec.Decode(&root); err != nil && err != io.EOF {
		return yaml.Node{}, fmt.Errorf("parsing config YAML: %w", err)
	}
	if err := normalizeConfigRoot(&root); err != nil {
		return yaml.Node{}, err
	}
	return root, nil
}

func validateConfigRootAPIVersion(root yaml.Node) error {
	doc := documentValueNode(&root)
	if doc == nil || doc.Kind == 0 {
		return requiredAPIVersionError()
	}
	if doc.Kind != yaml.MappingNode {
		return fmt.Errorf("parsing config YAML: expected mapping document")
	}
	node := mappingValueNode(doc, "apiVersion")
	if node == nil {
		return requiredAPIVersionError()
	}
	value := strings.TrimSpace(node.Value)
	if value == "" {
		return requiredAPIVersionError()
	}
	if value != ConfigAPIVersion {
		return fmt.Errorf("config validation: unsupported apiVersion %q", value)
	}
	return nil
}

func loadConfigValue(path string, root yaml.Node) (any, error) {
	doc := documentValueNode(&root)
	if doc == nil || doc.Kind == 0 {
		return nil, nil
	}

	var raw any
	if err := doc.Decode(&raw); err != nil {
		return nil, fmt.Errorf("parsing config YAML: %w", err)
	}

	normalized, err := normalizeConfigValue(raw)
	if err != nil {
		return nil, fmt.Errorf("parsing config YAML: %w", err)
	}
	if normalized != nil {
		root, ok := normalized.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected mapping document")
		}
		resolveRelativePathsInValue(path, root)
	}
	return normalized, nil
}

func loadValidatedConfigRoot(path string, lookup func(string) (string, bool), mode envMissingMode, sentinelPrefix string) (yaml.Node, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return yaml.Node{}, fmt.Errorf("reading config file: %w", err)
	}

	resolved, err := expandConfigInput(string(data), lookup, mode, sentinelPrefix)
	if err != nil {
		return yaml.Node{}, err
	}

	var root yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(resolved))
	if err := dec.Decode(&root); err != nil && err != io.EOF {
		return yaml.Node{}, fmt.Errorf("parsing config YAML: %w", err)
	}
	if err := normalizeConfigRoot(&root); err != nil {
		return yaml.Node{}, err
	}
	if err := validateConfigRootAPIVersion(root); err != nil {
		return yaml.Node{}, err
	}
	if err := rejectLegacyProvidersUIKey(&root); err != nil {
		return yaml.Node{}, err
	}

	validationRoot, err := cloneConfigRoot(root)
	if err != nil {
		return yaml.Node{}, err
	}
	if err := NormalizeOpaqueSecretRefs(&validationRoot, true); err != nil {
		return yaml.Node{}, err
	}
	normalizedData, err := yaml.Marshal(documentValueNode(&validationRoot))
	if err != nil {
		return yaml.Node{}, fmt.Errorf("marshaling config YAML: %w", err)
	}
	normalizedInput := string(normalizedData)
	if mode == envMissingSentinel {
		normalizedInput = restoreMissingEnvSentinels(normalizedInput, sentinelPrefix)
	}
	validationInput := normalizedInput
	if mode == envMissingSentinel || mode == envMissingPreserve {
		validationInput, _, err = expandEnvVariables(normalizedInput, func(string) (string, bool) {
			return "", false
		}, false)
		if err != nil {
			return yaml.Node{}, err
		}
	}
	var cfg Config
	dec = yaml.NewDecoder(strings.NewReader(validationInput))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && err != io.EOF {
		return yaml.Node{}, fmt.Errorf("parsing config YAML: %w", err)
	}

	return root, nil
}

func cloneConfigRoot(root yaml.Node) (yaml.Node, error) {
	data, err := yaml.Marshal(documentValueNode(&root))
	if err != nil {
		return yaml.Node{}, fmt.Errorf("marshaling config YAML: %w", err)
	}

	var clone yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	if err := dec.Decode(&clone); err != nil && err != io.EOF {
		return yaml.Node{}, fmt.Errorf("parsing config YAML: %w", err)
	}
	if err := normalizeConfigRoot(&clone); err != nil {
		return yaml.Node{}, err
	}
	return clone, nil
}

func expandConfigInput(input string, lookup func(string) (string, bool), mode envMissingMode, sentinelPrefix string) (string, error) {
	switch mode {
	case envMissingBlank:
		resolved, _, err := expandEnvVariables(input, lookup, false)
		return resolved, err
	case envMissingSentinel:
		return expandEnvVariablesWithMissingSentinels(input, lookup, sentinelPrefix)
	case envMissingPreserve:
		resolved, _, err := expandEnvVariables(input, lookup, true)
		return resolved, err
	default:
		return "", fmt.Errorf("unsupported env expansion mode %d", mode)
	}
}

func normalizeConfigValue(value any) (any, error) {
	switch current := value.(type) {
	case nil:
		return nil, nil
	case map[string]any:
		out := make(map[string]any, len(current))
		for key, child := range current {
			normalized, err := normalizeConfigValue(child)
			if err != nil {
				return nil, err
			}
			out[key] = normalized
		}
		return out, nil
	case map[any]any:
		out := make(map[string]any, len(current))
		for key, child := range current {
			keyString, ok := key.(string)
			if !ok {
				return nil, fmt.Errorf("expected string mapping key, got %T", key)
			}
			normalized, err := normalizeConfigValue(child)
			if err != nil {
				return nil, err
			}
			out[keyString] = normalized
		}
		return out, nil
	case []any:
		out := make([]any, len(current))
		for i, child := range current {
			normalized, err := normalizeConfigValue(child)
			if err != nil {
				return nil, err
			}
			out[i] = normalized
		}
		return out, nil
	default:
		return current, nil
	}
}

func mergeConfigValues(base, overlay any) any {
	if overlay == nil {
		return cloneConfigValue(base)
	}

	baseMap, baseIsMap := base.(map[string]any)
	overlayMap, overlayIsMap := overlay.(map[string]any)
	if baseIsMap && overlayIsMap {
		out := cloneConfigValue(baseMap).(map[string]any)
		for key, value := range overlayMap {
			if value == nil {
				delete(out, key)
				continue
			}
			out[key] = mergeConfigValues(out[key], value)
		}
		return out
	}

	return cloneConfigValue(overlay)
}

func cloneConfigValue(value any) any {
	switch current := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(current))
		for key, child := range current {
			out[key] = cloneConfigValue(child)
		}
		return out
	case []any:
		out := make([]any, len(current))
		for i, child := range current {
			out[i] = cloneConfigValue(child)
		}
		return out
	default:
		return current
	}
}

const (
	missingEnvSentinelPrefix = "__GESTALT_MISSING_ENV_"
	missingEnvSentinelSuffix = "__"
)

func firstMissingEnvSentinel(node *yaml.Node, sentinelPrefix string) string {
	node = documentValueNode(node)
	if node == nil {
		return ""
	}
	if node.Kind == yaml.ScalarNode {
		return firstMissingEnvSentinelInString(node.Value, sentinelPrefix)
	}
	for _, child := range node.Content {
		if name := firstMissingEnvSentinel(child, sentinelPrefix); name != "" {
			return name
		}
	}
	return ""
}

func firstMissingEnvSentinelInString(value, sentinelPrefix string) string {
	if sentinelPrefix == "" {
		return ""
	}
	for start := 0; start < len(value); {
		idx := strings.Index(value[start:], sentinelPrefix)
		if idx < 0 {
			break
		}
		idx += start + len(sentinelPrefix)
		end := strings.Index(value[idx:], missingEnvSentinelSuffix)
		if end < 0 {
			break
		}
		decoded, err := base64.RawURLEncoding.DecodeString(value[idx : idx+end])
		if err == nil {
			return string(decoded)
		}
		start = idx + end + len(missingEnvSentinelSuffix)
	}
	ref, ok, err := ParseSecretRefTransport(value)
	if err != nil || !ok {
		return ""
	}
	if name := firstMissingEnvSentinelInString(ref.Provider, sentinelPrefix); name != "" {
		return name
	}
	return firstMissingEnvSentinelInString(ref.Name, sentinelPrefix)
}

func restoreMissingEnvSentinels(input, sentinelPrefix string) string {
	if sentinelPrefix == "" {
		return input
	}
	var b strings.Builder
	b.Grow(len(input))
	for start := 0; start < len(input); {
		idx := strings.Index(input[start:], sentinelPrefix)
		if idx < 0 {
			b.WriteString(input[start:])
			break
		}
		idx += start
		b.WriteString(input[start:idx])
		encodedStart := idx + len(sentinelPrefix)
		end := strings.Index(input[encodedStart:], missingEnvSentinelSuffix)
		if end < 0 {
			b.WriteString(input[idx:])
			break
		}
		encodedEnd := encodedStart + end
		decoded, err := base64.RawURLEncoding.DecodeString(input[encodedStart:encodedEnd])
		if err != nil {
			b.WriteString(input[idx : encodedEnd+len(missingEnvSentinelSuffix)])
			start = encodedEnd + len(missingEnvSentinelSuffix)
			continue
		}
		b.WriteString("${")
		b.Write(decoded)
		b.WriteString("}")
		start = encodedEnd + len(missingEnvSentinelSuffix)
	}
	return b.String()
}

func restoreMissingEnvSentinelsInNode(node *yaml.Node, sentinelPrefix string) {
	if node == nil || sentinelPrefix == "" {
		return
	}
	node = documentValueNode(node)
	if node == nil {
		return
	}
	if node.Kind == yaml.ScalarNode {
		node.Value = restoreMissingEnvSentinels(node.Value, sentinelPrefix)
		return
	}
	for _, child := range node.Content {
		restoreMissingEnvSentinelsInNode(child, sentinelPrefix)
	}
}

func newMissingEnvSentinelPrefix() (string, error) {
	var token [9]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", fmt.Errorf("creating missing env sentinel: %w", err)
	}
	return missingEnvSentinelPrefix + base64.RawURLEncoding.EncodeToString(token[:]) + "_", nil
}

func parseEnvPlaceholder(key string) (name string, allowEmptyDefault bool, err error) {
	if !strings.Contains(key, ":-") {
		return key, false, nil
	}
	name, defaultValue, _ := strings.Cut(key, ":-")
	if name == "" {
		return "", false, fmt.Errorf("invalid environment placeholder ${%s}", key)
	}
	if defaultValue != "" {
		return "", false, fmt.Errorf("unsupported environment placeholder ${%s}: only ${%s:-} is supported for empty defaults", key, name)
	}
	return name, true, nil
}

func expandEnvVariables(input string, lookup func(string) (string, bool), preserveMissing bool) (string, string, error) {
	var firstMissing string
	resolved, err := expandConfigEnvPlaceholders(input, func(key string) (string, error) {
		name, allowEmptyDefault, err := parseEnvPlaceholder(key)
		if err != nil {
			return "", err
		}
		if val, ok := lookup(name); ok {
			return val, nil
		}
		filePath, ok := lookup(name + "_FILE")
		if !ok || filePath == "" {
			if allowEmptyDefault {
				return "", nil
			}
			if preserveMissing {
				if firstMissing == "" {
					firstMissing = name
				}
				return "${" + key + "}", nil
			}
			return "", nil
		}
		data, err := os.ReadFile(filePath)
		if err != nil {
			return "", fmt.Errorf("resolving %s_FILE: %w", name, err)
		}
		return strings.TrimRight(string(data), "\r\n"), nil
	})
	if err != nil {
		return "", "", fmt.Errorf("expanding config environment variables: %w", err)
	}
	return resolved, firstMissing, nil
}

func expandEnvVariablesWithMissingSentinels(input string, lookup func(string) (string, bool), sentinelPrefix string) (string, error) {
	resolved, err := expandConfigEnvPlaceholders(input, func(key string) (string, error) {
		name, allowEmptyDefault, err := parseEnvPlaceholder(key)
		if err != nil {
			return "", err
		}
		if val, ok := lookup(name); ok {
			return val, nil
		}
		filePath, ok := lookup(name + "_FILE")
		if !ok || filePath == "" {
			if allowEmptyDefault {
				return "", nil
			}
			return sentinelPrefix + base64.RawURLEncoding.EncodeToString([]byte(name)) + missingEnvSentinelSuffix, nil
		}
		data, err := os.ReadFile(filePath)
		if err != nil {
			return "", fmt.Errorf("resolving %s_FILE: %w", name, err)
		}
		return strings.TrimRight(string(data), "\r\n"), nil
	})
	if err != nil {
		return "", fmt.Errorf("expanding config environment variables: %w", err)
	}
	return resolved, nil
}

func expandConfigEnvPlaceholders(input string, resolve func(string) (string, error)) (string, error) {
	var b strings.Builder
	for i := 0; i < len(input); {
		if input[i] != '$' {
			next := strings.IndexByte(input[i:], '$')
			if next < 0 {
				b.WriteString(input[i:])
				break
			}
			b.WriteString(input[i : i+next])
			i += next
			continue
		}
		if i+1 >= len(input) {
			b.WriteByte(input[i])
			i++
			continue
		}
		if input[i+1] == '{' {
			end := strings.IndexByte(input[i+2:], '}')
			if end < 0 {
				b.WriteByte(input[i])
				i++
				continue
			}
			keyEnd := i + 2 + end
			key := input[i+2 : keyEnd]
			if !isConfigEnvPlaceholderKey(key) {
				b.WriteByte(input[i])
				i++
				continue
			}
			resolved, err := resolve(key)
			if err != nil {
				return "", err
			}
			b.WriteString(resolved)
			i = keyEnd + 1
			continue
		}
		if !isConfigEnvNameStart(input[i+1]) {
			b.WriteByte(input[i])
			i++
			continue
		}
		keyEnd := i + 2
		for keyEnd < len(input) && isConfigEnvNameChar(input[keyEnd]) {
			keyEnd++
		}
		resolved, err := resolve(input[i+1 : keyEnd])
		if err != nil {
			return "", err
		}
		b.WriteString(resolved)
		i = keyEnd
	}
	return b.String(), nil
}

func isConfigEnvPlaceholderKey(key string) bool {
	name, _, hasDefault := strings.Cut(key, ":-")
	if !isConfigEnvName(name) {
		return false
	}
	return hasDefault || name == key
}

func isConfigEnvName(name string) bool {
	if name == "" || !isConfigEnvNameStart(name[0]) {
		return false
	}
	for i := 1; i < len(name); i++ {
		if !isConfigEnvNameChar(name[i]) {
			return false
		}
	}
	return true
}

func isConfigEnvNameStart(ch byte) bool {
	return ch == '_' || (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z')
}

func isConfigEnvNameChar(ch byte) bool {
	return isConfigEnvNameStart(ch) || (ch >= '0' && ch <= '9')
}

func overlayEnvIntoNode(node yaml.Node, lookup func(string) (string, bool), preserveMissing bool) (yaml.Node, error) {
	data, err := yaml.Marshal(&node)
	if err != nil {
		return yaml.Node{}, fmt.Errorf("marshaling config node: %w", err)
	}

	resolved, _, err := expandEnvVariables(string(data), lookup, preserveMissing)
	if err != nil {
		return yaml.Node{}, err
	}

	var out yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(resolved))
	if err := dec.Decode(&out); err != nil && err != io.EOF {
		return yaml.Node{}, fmt.Errorf("parsing config YAML: %w", err)
	}
	if out.Kind == yaml.DocumentNode && len(out.Content) == 1 {
		return *out.Content[0], nil
	}
	return out, nil
}

func applyDefaults(cfg *Config) {
	if cfg.Server.Public.Port == 0 {
		cfg.Server.Public.Port = 8080
	}
	if cfg.Connections == nil {
		cfg.Connections = map[string]*ConnectionDef{}
	}
	cfg.Apps = nonNilProviderEntryMap(cfg.Apps)
	cfg.Workflows.Definitions = nonNilWorkflowDefinitionMap(cfg.Workflows.Definitions)
	cfg.Providers.Identity = nonNilProviderEntryMap(cfg.Providers.Identity)
	cfg.Providers.Authorization = nonNilProviderEntryMap(cfg.Providers.Authorization)
	cfg.Providers.ExternalCredentials = applyDefaultSourceProviderEntries(cfg.Providers.ExternalCredentials, DefaultProviderInstance, DefaultProviderSource(DefaultExternalCredentialsProvider, DefaultExternalCredentialsVersion))
	cfg.Providers.Secrets = applyDefaultBuiltinProviderEntries(cfg.Providers.Secrets, DefaultProviderInstance, "env")
	cfg.Providers.Telemetry = applyDefaultBuiltinProviderEntries(cfg.Providers.Telemetry, DefaultProviderInstance, "stdout")
	cfg.Providers.Audit = applyDefaultBuiltinProviderEntries(cfg.Providers.Audit, DefaultProviderInstance, "inherit")
	cfg.Providers.IndexedDB = nonNilProviderEntryMap(cfg.Providers.IndexedDB)
	cfg.Providers.Cache = nonNilProviderEntryMap(cfg.Providers.Cache)
	cfg.Providers.S3 = nonNilProviderEntryMap(cfg.Providers.S3)
	cfg.Providers.Workflow = nonNilProviderEntryMap(cfg.Providers.Workflow)
	cfg.Providers.Agent = nonNilProviderEntryMap(cfg.Providers.Agent)
}

func nonNilWorkflowDefinitionMap(in map[string]WorkflowDefinitionConfig) map[string]WorkflowDefinitionConfig {
	if in == nil {
		return map[string]WorkflowDefinitionConfig{}
	}
	return in
}

func normalizeProviderSourceShapes(cfg *Config) {
	if cfg == nil {
		return
	}
	cfg.APIVersion = strings.TrimSpace(cfg.APIVersion)

	normalizeEntry := func(kind string, entry *ProviderEntry) {
		if entry == nil {
			return
		}
		normalizeProviderSource(kind, &entry.Source)
	}

	for _, entry := range cfg.Apps {
		normalizeEntry(providermanifestv1.KindApp, entry)
	}
	for _, collection := range []struct {
		kind    string
		entries map[string]*ProviderEntry
	}{
		{providermanifestv1.KindIdentity, cfg.Providers.Identity},
		{providermanifestv1.KindAuthorization, cfg.Providers.Authorization},
		{providermanifestv1.KindExternalCredentials, cfg.Providers.ExternalCredentials},
		{providermanifestv1.KindSecrets, cfg.Providers.Secrets},
		{string(HostProviderKindTelemetry), cfg.Providers.Telemetry},
		{string(HostProviderKindAudit), cfg.Providers.Audit},
		{providermanifestv1.KindIndexedDB, cfg.Providers.IndexedDB},
		{providermanifestv1.KindCache, cfg.Providers.Cache},
		{providermanifestv1.KindS3, cfg.Providers.S3},
		{string(HostProviderKindWorkflow), cfg.Providers.Workflow},
		{string(HostProviderKindAgent), cfg.Providers.Agent},
	} {
		for _, entry := range collection.entries {
			normalizeEntry(collection.kind, entry)
		}
	}
	for _, entry := range cfg.Runtime.Providers {
		if entry != nil {
			normalizeEntry(providermanifestv1.KindRuntime, &entry.ProviderEntry)
		}
	}
}

func normalizeProviderSource(kind string, source *ProviderSource) {
	if source == nil {
		return
	}
	source.scalar = strings.TrimSpace(source.scalar)
	source.Path = strings.TrimSpace(source.Path)
	source.metadataURL = strings.TrimSpace(source.metadataURL)
	source.metadataPath = strings.TrimSpace(source.metadataPath)
	source.packageRepo = strings.TrimSpace(source.packageRepo)
	source.packageName = strings.TrimSpace(source.packageName)
	source.packageVersion = strings.TrimSpace(source.packageVersion)
	source.resolvedMetadataURL = strings.TrimSpace(source.resolvedMetadataURL)
	source.resolvedVersion = strings.TrimSpace(source.resolvedVersion)
	source.unsupported = strings.TrimSpace(source.unsupported)
	source.Auth = cloneSourceAuthDef(source.Auth)
	if source.Path != "" && source.metadataPath == "" && isLocalReleaseMetadataPath(source.Path) {
		source.metadataPath = source.Path
		source.Path = ""
	}
	if source.GitHubRelease != nil {
		source.GitHubRelease = cloneGitHubReleaseSourceDef(source.GitHubRelease)
	}
	if source.Builtin != "" || source.Path != "" || source.metadataURL != "" || source.metadataPath != "" || source.packageName != "" || source.GitHubRelease != nil {
		source.scalar = ""
		return
	}
	if source.scalar == "" {
		return
	}
	switch {
	case isBuiltinScalarSource(kind, source.scalar):
		source.Builtin = source.scalar
	case looksLikeMetadataURL(source.scalar):
		source.metadataURL = source.scalar
	case looksLikeUnsupportedScalarSource(source.scalar):
		source.unsupported = source.scalar
	case isLocalReleaseMetadataPath(source.scalar):
		source.metadataPath = source.scalar
	default:
		source.Path = source.scalar
	}
	source.scalar = ""
}

func isLocalReleaseMetadataPath(value string) bool {
	return path.Base(filepath.ToSlash(strings.TrimSpace(value))) == "provider-release.yaml"
}

func isBuiltinScalarSource(kind, source string) bool {
	switch kind {
	case providermanifestv1.KindSecrets:
		switch source {
		case "env", "file":
			return true
		}
	case string(HostProviderKindTelemetry):
		switch source {
		case "noop", "stdout", "otlp":
			return true
		}
	case string(HostProviderKindAudit):
		switch source {
		case "inherit", "noop", "stdout", "otlp":
			return true
		}
	}
	return false
}

func looksLikeMetadataURL(value string) bool {
	parsed, err := url.ParseRequestURI(strings.TrimSpace(value))
	if err != nil {
		return false
	}
	switch parsed.Scheme {
	case "http", "https":
		return parsed.Host != ""
	default:
		return false
	}
}

func looksLikeUnsupportedScalarSource(value string) bool {
	trimmed := strings.TrimSpace(value)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "git+") {
		return true
	}
	if strings.Contains(trimmed, "://") {
		parsed, err := url.ParseRequestURI(trimmed)
		if err != nil {
			return true
		}
		switch parsed.Scheme {
		case "http", "https":
			return true
		default:
			return parsed.Scheme != ""
		}
	}
	for _, prefix := range []string{"http:", "https:", "ssh:", "file:", "ftp:", "ftps:"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func nonNilProviderEntryMap(entries map[string]*ProviderEntry) map[string]*ProviderEntry {
	if entries == nil {
		return make(map[string]*ProviderEntry)
	}
	return entries
}

func applyDefaultBuiltinProviderEntries(entries map[string]*ProviderEntry, defaultName, builtin string) map[string]*ProviderEntry {
	if len(entries) == 0 {
		return map[string]*ProviderEntry{
			defaultName: {
				Source:  ProviderSource{Builtin: builtin},
				Default: true,
			},
		}
	}
	for _, entry := range entries {
		if entry == nil || entry.Source.IsBuiltin() || entry.Source.IsMetadataURL() || entry.Source.IsGitHubRelease() || entry.Source.IsGit() || entry.Source.IsLocalMetadataPath() || entry.Source.IsLocal() || entry.Source.IsPackage() || entry.Source.UnsupportedURL() != "" {
			continue
		}
		entry.Source.Builtin = builtin
	}
	return entries
}

func applyDefaultSourceProviderEntries(entries map[string]*ProviderEntry, defaultName string, source ProviderSource) map[string]*ProviderEntry {
	if len(entries) == 0 {
		return map[string]*ProviderEntry{
			defaultName: {
				Source:  source,
				Default: true,
			},
		}
	}
	return entries
}

func normalizeAuthorizationConfig(cfg *Config) error {
	if cfg == nil {
		return nil
	}
	cfg.Authorization = normalizedAuthorizationConfig(cfg.Authorization)
	return nil
}

func normalizedAuthorizationConfig(cfg AuthorizationConfig) AuthorizationConfig {
	if len(cfg.Models) == 0 {
		cfg.Models = nil
	} else {
		models := make(map[string]AuthorizationModelDef, len(cfg.Models))
		for name, model := range cfg.Models {
			models[name] = normalizedAuthorizationModelDef(model)
		}
		cfg.Models = models
	}
	if len(cfg.Relationships) == 0 {
		cfg.Relationships = nil
	} else {
		for i := range cfg.Relationships {
			cfg.Relationships[i] = normalizedAuthorizationRelationshipDef(cfg.Relationships[i])
		}
	}
	if len(cfg.ResourceTypes) == 0 {
		cfg.ResourceTypes = nil
	} else {
		resourceTypes := make(map[string]AuthorizationResourcePolicyDef, len(cfg.ResourceTypes))
		for name, policy := range cfg.ResourceTypes {
			resourceTypes[name] = policy
		}
		cfg.ResourceTypes = resourceTypes
	}
	return cfg
}

func normalizedAuthorizationModelDef(def AuthorizationModelDef) AuthorizationModelDef {
	def.Source = normalizedAuthorizationSourceMetadataDef(def.Source)
	if len(def.ResourceTypes) == 0 {
		def.ResourceTypes = nil
		return def
	}
	resourceTypes := make(map[string]AuthorizationResourceTypeDef, len(def.ResourceTypes))
	for name, resourceType := range def.ResourceTypes {
		resourceTypes[name] = normalizedAuthorizationResourceTypeDef(resourceType)
	}
	def.ResourceTypes = resourceTypes
	return def
}

func normalizedAuthorizationResourceTypeDef(def AuthorizationResourceTypeDef) AuthorizationResourceTypeDef {
	def.DefaultRole = strings.TrimSpace(def.DefaultRole)
	def.Source = normalizedAuthorizationSourceMetadataDef(def.Source)
	if len(def.Relations) == 0 {
		def.Relations = nil
	} else {
		relations := make(map[string]AuthorizationRelationDef, len(def.Relations))
		for name, relation := range def.Relations {
			relations[name] = normalizedAuthorizationRelationDef(relation)
		}
		def.Relations = relations
	}
	if len(def.Actions) == 0 {
		def.Actions = nil
	} else {
		actions := make(map[string]AuthorizationActionDef, len(def.Actions))
		for name, action := range def.Actions {
			actions[name] = normalizedAuthorizationActionDef(action)
		}
		def.Actions = actions
	}
	return def
}

func normalizedAuthorizationRelationDef(def AuthorizationRelationDef) AuthorizationRelationDef {
	def.SubjectTypes = trimAuthorizationStringSlice(def.SubjectTypes)
	for i := range def.AllowedTargets {
		def.AllowedTargets[i].SubjectType = strings.TrimSpace(def.AllowedTargets[i].SubjectType)
		def.AllowedTargets[i].ResourceType = strings.TrimSpace(def.AllowedTargets[i].ResourceType)
		if def.AllowedTargets[i].SubjectSet != nil {
			def.AllowedTargets[i].SubjectSet.ResourceType = strings.TrimSpace(def.AllowedTargets[i].SubjectSet.ResourceType)
			def.AllowedTargets[i].SubjectSet.Relation = strings.TrimSpace(def.AllowedTargets[i].SubjectSet.Relation)
		}
	}
	def.Source = normalizedAuthorizationSourceMetadataDef(def.Source)
	return def
}

func normalizedAuthorizationActionDef(def AuthorizationActionDef) AuthorizationActionDef {
	def.Relations = trimAuthorizationStringSlice(def.Relations)
	def.Source = normalizedAuthorizationSourceMetadataDef(def.Source)
	return def
}

func normalizedAuthorizationRelationshipDef(def AuthorizationRelationshipDef) AuthorizationRelationshipDef {
	def.Subject = normalizedAuthorizationSubjectDef(def.Subject)
	def.Relation = strings.TrimSpace(def.Relation)
	def.Resource = normalizedAuthorizationResourceDef(def.Resource)
	def.Target = normalizedAuthorizationRelationshipTargetDef(def.Target)
	def.Source = normalizedAuthorizationSourceMetadataDef(def.Source)
	if len(def.Properties) == 0 {
		def.Properties = nil
	} else {
		properties := make(map[string]string, len(def.Properties))
		for key, value := range def.Properties {
			properties[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
		def.Properties = properties
	}
	return def
}

func normalizedAuthorizationSubjectDef(def AuthorizationSubjectDef) AuthorizationSubjectDef {
	def.Type = strings.TrimSpace(def.Type)
	def.ID = strings.TrimSpace(def.ID)
	def.Email = strings.ToLower(strings.TrimSpace(def.Email))
	if len(def.Properties) == 0 {
		def.Properties = nil
	} else {
		properties := make(map[string]string, len(def.Properties))
		for key, value := range def.Properties {
			properties[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
		def.Properties = properties
	}
	return def
}

func normalizedAuthorizationResourceDef(def AuthorizationResourceDef) AuthorizationResourceDef {
	def.Type = strings.TrimSpace(def.Type)
	def.ID = strings.TrimSpace(def.ID)
	if len(def.Properties) == 0 {
		def.Properties = nil
	} else {
		properties := make(map[string]string, len(def.Properties))
		for key, value := range def.Properties {
			properties[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
		def.Properties = properties
	}
	return def
}

func normalizedAuthorizationRelationshipTargetDef(def AuthorizationRelationshipTargetDef) AuthorizationRelationshipTargetDef {
	if def.Subject != nil {
		subject := normalizedAuthorizationSubjectDef(*def.Subject)
		def.Subject = &subject
	}
	if def.Resource != nil {
		resource := normalizedAuthorizationResourceDef(*def.Resource)
		def.Resource = &resource
	}
	if def.SubjectSet != nil {
		subjectSet := *def.SubjectSet
		subjectSet.Resource = normalizedAuthorizationResourceDef(subjectSet.Resource)
		subjectSet.Relation = strings.TrimSpace(subjectSet.Relation)
		def.SubjectSet = &subjectSet
	}
	return def
}

func normalizedAuthorizationSourceMetadataDef(def AuthorizationSourceMetadataDef) AuthorizationSourceMetadataDef {
	def.Layer = strings.TrimSpace(def.Layer)
	def.ID = strings.TrimSpace(def.ID)
	def.OwnerKind = strings.TrimSpace(def.OwnerKind)
	def.OwnerID = strings.TrimSpace(def.OwnerID)
	return def
}

func trimAuthorizationStringSlice(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = strings.TrimSpace(value)
	}
	return out
}

func normalizeAdminConfig(cfg *Config) error {
	if cfg == nil {
		return nil
	}
	admin := cfg.Server.Admin
	admin.AuthorizationPolicy = strings.TrimSpace(admin.AuthorizationPolicy)
	admin.AuthorizationAction = strings.TrimSpace(admin.AuthorizationAction)
	if len(admin.AllowedRoles) == 0 {
		if admin.AuthorizationPolicy != "" {
			admin.AllowedRoles = []string{"admin"}
		} else {
			admin.AllowedRoles = nil
		}
		cfg.Server.Admin = admin
		return nil
	}

	roles, err := packageio.NormalizeUIAllowedRoles("server.admin.allowedRoles", admin.AllowedRoles)
	if err != nil {
		return fmt.Errorf("normalize admin config: %w", err)
	}
	admin.AllowedRoles = roles
	cfg.Server.Admin = admin
	return nil
}

func normalizeUserLookupConfig(cfg *Config) error {
	if cfg == nil {
		return nil
	}
	lookup := cfg.Server.UserLookup
	lookup.AuthorizationPolicy = strings.TrimSpace(lookup.AuthorizationPolicy)
	if len(lookup.AllowedRoles) == 0 {
		lookup.AllowedRoles = nil
		cfg.Server.UserLookup = lookup
		return nil
	}
	roles, err := packageio.NormalizeUIAllowedRoles("server.userLookup.allowedRoles", lookup.AllowedRoles)
	if err != nil {
		return fmt.Errorf("normalize user lookup config: %w", err)
	}
	lookup.AllowedRoles = roles
	cfg.Server.UserLookup = lookup
	return nil
}

func resolveBaseURL(cfg *Config) {
	cfg.Server.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.Server.BaseURL), "/")
	cfg.Server.Management.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.Server.Management.BaseURL), "/")
	cfg.Server.Runtime.RelayBaseURL = strings.TrimRight(strings.TrimSpace(cfg.Server.Runtime.RelayBaseURL), "/")
}

func resolveRelativePathsInValue(configPath string, root map[string]any) {
	baseDir := filepath.Dir(configPath)
	if absPath, err := filepath.Abs(configPath); err == nil {
		baseDir = filepath.Dir(absPath)
	}

	if server := nestedMap(root, "server"); server != nil {
		resolveRelativeStringField(server, "artifactsDir", baseDir)
	}

	if authorization := nestedMap(root, "authorization"); authorization != nil {
		resolveRelativeStringField(authorization, "seedFile", baseDir)
	}

	if providers := nestedMap(root, "providers"); providers != nil {
		for _, section := range []struct {
			key  string
			kind string
		}{
			{key: "identity", kind: providermanifestv1.KindIdentity},
			{key: "authorization", kind: providermanifestv1.KindAuthorization},
			{key: "externalCredentials", kind: providermanifestv1.KindExternalCredentials},
			{key: "secrets", kind: providermanifestv1.KindSecrets},
			{key: "telemetry", kind: string(HostProviderKindTelemetry)},
			{key: "audit", kind: string(HostProviderKindAudit)},
			{key: "indexeddb", kind: providermanifestv1.KindIndexedDB},
			{key: "cache", kind: providermanifestv1.KindCache},
			{key: "s3", kind: providermanifestv1.KindS3},
			{key: "workflow", kind: string(HostProviderKindWorkflow)},
			{key: "agent", kind: string(HostProviderKindAgent)},
		} {
			for _, entry := range mapValues(nestedMap(providers, section.key)) {
				resolveRelativePathsInEntry(section.kind, entry, baseDir)
			}
		}
	}
	if runtimeConfig := nestedMap(root, "runtime"); runtimeConfig != nil {
		for _, entry := range mapValues(nestedMap(runtimeConfig, "providers")) {
			resolveRelativePathsInEntry(providermanifestv1.KindRuntime, entry, baseDir)
		}
	}

	for _, entry := range mapValues(nestedMap(root, "apps")) {
		resolveRelativePathsInEntry(providermanifestv1.KindApp, entry, baseDir)
	}
}

func resolveRelativePathsInEntry(kind string, entry map[string]any, baseDir string) {
	if entry == nil {
		return
	}
	resolveRelativeStringField(entry, "iconFile", baseDir)
	if harnesses, ok := entry["harnesses"].(map[string]any); ok {
		for _, harness := range mapValues(harnesses) {
			resolveRelativeStringField(harness, "workingDirectory", baseDir)
		}
	}
	if lifecycle, ok := entry["lifecycle"].(map[string]any); ok {
		if hooks, ok := lifecycle["sessionStart"].([]any); ok {
			for _, value := range hooks {
				if hook, ok := value.(map[string]any); ok {
					resolveRelativeStringField(hook, "cwd", baseDir)
				}
			}
		}
	}
	if source, ok := entry["source"].(map[string]any); ok {
		resolveRelativeStringField(source, "path", baseDir)
		return
	}
	sourceValue, ok := entry["source"].(string)
	if !ok {
		return
	}
	sourceValue = strings.TrimSpace(sourceValue)
	if sourceValue == "" || isBuiltinScalarSource(kind, sourceValue) || looksLikeMetadataURL(sourceValue) || looksLikeUnsupportedScalarSource(sourceValue) {
		return
	}
	entry["source"] = resolveRelativeConfigValue(baseDir, sourceValue)
}

func resolveRelativeStringField(fields map[string]any, key, baseDir string) {
	if fields == nil {
		return
	}
	value, ok := fields[key].(string)
	if !ok {
		return
	}
	fields[key] = resolveRelativeConfigValue(baseDir, value)
}

func nestedMap(root map[string]any, key string) map[string]any {
	if root == nil {
		return nil
	}
	current, _ := root[key].(map[string]any)
	return current
}

func mapValues(entries map[string]any) []map[string]any {
	if len(entries) == 0 {
		return nil
	}
	values := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		entryMap, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		values = append(values, entryMap)
	}
	return values
}

func resolveRelativePaths(configPath string, cfg *Config) {
	baseDir := filepath.Dir(configPath)
	if absPath, err := filepath.Abs(configPath); err == nil {
		baseDir = filepath.Dir(absPath)
	}

	resolveEntry := func(entry *ProviderEntry) {
		if entry == nil {
			return
		}
		entry.IconFile = resolveRelativePath(baseDir, entry.IconFile)
		entry.Source.Path = resolveRelativePath(baseDir, entry.Source.Path)
		entry.Source.metadataPath = resolveRelativePath(baseDir, entry.Source.metadataPath)
		for _, harness := range entry.Harnesses {
			if harness != nil {
				harness.WorkingDirectory = resolveRelativePath(baseDir, harness.WorkingDirectory)
			}
		}
		if entry.Lifecycle != nil {
			for i := range entry.Lifecycle.SessionStart {
				entry.Lifecycle.SessionStart[i].CWD = resolveRelativePath(baseDir, entry.Lifecycle.SessionStart[i].CWD)
			}
		}
	}

	for _, entry := range cfg.Providers.Identity {
		resolveEntry(entry)
	}
	for _, entry := range cfg.Providers.Authorization {
		resolveEntry(entry)
	}
	for _, entry := range cfg.Providers.ExternalCredentials {
		resolveEntry(entry)
	}
	for _, entry := range cfg.Providers.Secrets {
		resolveEntry(entry)
	}
	for _, entry := range cfg.Providers.Telemetry {
		resolveEntry(entry)
	}
	for _, entry := range cfg.Providers.Audit {
		resolveEntry(entry)
	}
	for _, entry := range cfg.Providers.IndexedDB {
		resolveEntry(entry)
	}
	for _, entry := range cfg.Providers.Cache {
		resolveEntry(entry)
	}
	for _, entry := range cfg.Providers.S3 {
		resolveEntry(entry)
	}
	for _, entry := range cfg.Providers.Workflow {
		resolveEntry(entry)
	}
	for _, entry := range cfg.Providers.Agent {
		resolveEntry(entry)
	}
	for _, entry := range cfg.Runtime.Providers {
		if entry != nil {
			resolveEntry(&entry.ProviderEntry)
		}
	}
	for _, entry := range cfg.Apps {
		resolveEntry(entry)
	}
}

func resolveRelativePath(baseDir, value string) string {
	return resolveRelativeConfigValue(baseDir, value)
}

func resolveRelativeConfigValue(baseDir, value string) string {
	if value == "" || filepath.IsAbs(value) {
		return value
	}
	if strings.Contains(value, "${") {
		return value
	}
	return filepath.Clean(filepath.Join(baseDir, value))
}

func ParseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, fmt.Errorf("empty duration string")
	}
	if strings.HasSuffix(s, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil {
			return 0, fmt.Errorf("invalid day duration %q: %w", s, err)
		}
		if days <= 0 {
			return 0, fmt.Errorf("duration must be positive, got %q", s)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, err
	}
	if d <= 0 {
		return 0, fmt.Errorf("duration must be positive, got %q", s)
	}
	return d, nil
}

func NodeToMap(node yaml.Node) (map[string]any, error) {
	if node.Kind == 0 {
		return nil, nil
	}
	var out map[string]any
	if err := node.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}
