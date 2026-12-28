package principal

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/valon-technologies/gestalt/server/core"
	"github.com/valon-technologies/gestalt/server/services/identity"
	"github.com/valon-technologies/gestalt/server/services/observability/metricutil"
)

type Resolver struct {
	auth         core.IdentityProvider
	providerName string
	sessions     *sessionCache
}

// ResolverOption configures a Resolver.
type ResolverOption func(*Resolver)

// WithSessionCacheTTL caches principals resolved by ResolveSessionToken for
// ttl. A session that ends within ttl keeps resolving on this instance until
// its entry expires. A ttl of zero or less disables the cache.
func WithSessionCacheTTL(ttl time.Duration) ResolverOption {
	return func(r *Resolver) {
		if ttl > 0 {
			r.sessions = newSessionCache(ttl, time.Now)
		}
	}
}

func NewResolver(auth core.IdentityProvider, opts ...ResolverOption) *Resolver {
	return NewResolverNamed("", auth, opts...)
}

func NewResolverNamed(providerName string, auth core.IdentityProvider, opts ...ResolverOption) *Resolver {
	name := strings.TrimSpace(providerName)
	switch {
	case auth == nil && name == "":
		name = "none"
	case name == "":
		name = "identity"
	}
	r := &Resolver{auth: auth, providerName: name}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// ResolveSessionToken resolves a browser session token, using the session
// cache when one is configured. Bearer and API tokens must use ResolveToken so
// that revoking them takes effect immediately.
func (r *Resolver) ResolveSessionToken(ctx context.Context, token string) (*Principal, error) {
	if r.sessions == nil || strings.TrimSpace(token) == "" {
		return r.ResolveToken(ctx, token)
	}
	return r.sessions.resolve(ctx, token, func(ctx context.Context) (*Principal, error) {
		return r.ResolveToken(ctx, token)
	})
}

func (r *Resolver) ResolveToken(ctx context.Context, token string) (*Principal, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrInvalidToken
	}

	startedAt := time.Now()
	provider := r.providerName
	if r.auth == nil {
		metricutil.RecordAuthMetrics(ctx, startedAt, provider, "introspect", true)
		return nil, ErrInvalidToken
	}

	resp, err := r.auth.Introspect(ctx, &core.IntrospectRequest{Token: token})
	metricutil.RecordAuthMetrics(ctx, startedAt, provider, "introspect", err != nil || resp == nil || !resp.Active)
	if err != nil {
		return nil, err
	}
	if resp != nil && resp.Active {
		subject := strings.TrimSpace(resp.Subject)
		if _, _, ok := core.ParseSubjectID(subject); !ok {
			return nil, ErrInvalidToken
		}
		return r.enrichPrincipalWithUserInfo(ctx, token, principalFromIntrospection(resp)), nil
	}
	return nil, ErrInvalidToken
}

func (r *Resolver) ResolveEmail(email string) *Principal {
	return &Principal{
		Identity: &core.UserIdentity{Email: email},
		Kind:     KindUser,
		Source:   SourceEnv,
	}
}

func (r *Resolver) enrichPrincipalWithUserInfo(ctx context.Context, accessToken string, p *Principal) *Principal {
	p = Canonicalized(p)
	accessToken = strings.TrimSpace(accessToken)
	if r.auth == nil || p == nil || accessToken == "" || strings.TrimSpace(p.SubjectID) == "" {
		return p
	}

	startedAt := time.Now()
	userInfoCtx := identity.WithCallerBearerToken(ctx, accessToken)
	userInfo, err := r.auth.UserInfo(userInfoCtx, &core.UserInfoRequest{})
	metricutil.RecordAuthMetrics(ctx, startedAt, r.providerName, "userinfo", userInfoLookupFailed(err))
	if err != nil {
		if !errors.Is(err, core.ErrNotFound) {
			slog.WarnContext(ctx, "identity provider userinfo lookup failed", "error", err)
		}
		return p
	}
	if userInfo == nil {
		return p
	}

	introspectedSubject := strings.TrimSpace(p.SubjectID)
	if subjectID := strings.TrimSpace(userInfo.SubjectID); subjectID != "" && subjectID != introspectedSubject {
		slog.WarnContext(ctx, "identity provider userinfo subject mismatch",
			"introspected_subject", introspectedSubject,
			"userinfo_subject", subjectID,
		)
		return p
	}

	clone := *p
	if clone.Identity == nil {
		clone.Identity = &core.UserIdentity{}
	}
	if email := strings.TrimSpace(userInfo.Email); email != "" {
		clone.Identity.Email = email
	}
	if name := strings.TrimSpace(userInfo.Name); name != "" {
		clone.Identity.DisplayName = name
		clone.DisplayName = name
	}
	if clone.Identity.Email == "" && clone.UserID == "" {
		if suffix := UserIDFromSubjectID(clone.SubjectID); strings.Contains(suffix, "@") {
			clone.Identity.Email = suffix
		}
	}
	return Canonicalize(&clone)
}

func userInfoLookupFailed(err error) bool {
	if err == nil {
		return false
	}
	return !errors.Is(err, core.ErrNotFound)
}

func principalFromIntrospection(resp *core.IntrospectResponse) *Principal {
	if resp == nil || !resp.Active {
		return nil
	}
	p := &Principal{
		SubjectID: strings.TrimSpace(resp.Subject),
		Scopes:    ParseScopeString(resp.Scope),
		ClientID:  strings.TrimSpace(resp.ClientID),
		Audience:  append([]string(nil), resp.Audience...),
		Source:    SourceBearer,
	}
	if suffix := UserIDFromSubjectID(p.SubjectID); suffix != "" {
		if strings.Contains(suffix, "@") {
			p.Identity = &core.UserIdentity{Email: suffix}
			p.Kind = KindUser
		} else {
			p.UserID = suffix
			p.Kind = KindUser
		}
	} else if kind := KindFromSubjectID(p.SubjectID); kind != "" {
		p.Kind = kind
	}
	return Canonicalize(p)
}

func ParseScopeString(scope string) []string {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return nil
	}
	parts := strings.Fields(scope)
	if len(parts) == 0 {
		return nil
	}
	return parts
}
