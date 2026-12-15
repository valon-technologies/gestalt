package gestalt

import (
	"context"
)

// SecretsProvider serves secret lookups for providers that need host-managed
// secret material.
type SecretsProvider interface {
	Provider
	GetSecret(ctx context.Context, name string) (string, error)
}

// SecretWriter is an optional interface for secrets providers that store
// ciphertext encrypted by the host. Providers that do not implement it answer
// PutSecret with UNIMPLEMENTED.
type SecretWriter interface {
	PutSecret(ctx context.Context, name string, ciphertext []byte) error
}
