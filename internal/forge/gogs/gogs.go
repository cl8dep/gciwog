// Package gogs implements forge.Forge for Gogs instances.
// Gogs shares the same /api/v1/ REST API as Forgejo; the only difference is
// the webhook signature header (X-Gogs-Signature vs X-Gitea-Signature).
package gogs

import "gciwog/internal/forge/forgejo"

// New creates a Forge that talks to a Gogs instance.
func New(baseURL, webhookSecret, botToken string) (*forgejo.Forge, error) {
	return forgejo.NewGogs(baseURL, webhookSecret, botToken)
}
