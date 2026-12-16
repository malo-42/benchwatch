package github

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
)

// Headers of a webhook delivery.
const (
	EventHeader     = "X-GitHub-Event"      // the name of the event
	DeliveryHeader  = "X-GitHub-Delivery"   // the unique ID of the delivery
	SignatureHeader = "X-Hub-Signature-256" // "sha256=" and the HMAC of the body
)

// MaxPayload is the size of the largest payload that GitHub delivers.
const MaxPayload = 25 << 20

var (
	// ErrSignature is returned when a delivery is not signed with the
	// secret of the webhook.
	ErrSignature = errors.New("github: invalid webhook signature")
	// ErrUnhandledEvent is returned by ParseWebhook for an event that
	// benchwatch does not use.
	ErrUnhandledEvent = errors.New("github: unhandled webhook event")
)

// Sign returns the signature of body with secret, in the format of the
// X-Hub-Signature-256 header: "sha256=" followed by the HMAC-SHA256 of the
// body, in hexadecimal.
func Sign(secret, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature checks that header, the X-Hub-Signature-256 header of a
// delivery, is the signature of body with secret. The comparison takes the
// same time whatever the header, so that it reveals nothing of the
// expected signature. It returns an error wrapping ErrSignature otherwise.
func VerifySignature(secret, body []byte, header string) error {
	if len(secret) == 0 {
		return fmt.Errorf("%w: no secret to check it with", ErrSignature)
	}
	got, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return fmt.Errorf("%w: the %s header is missing or not sha256", ErrSignature, SignatureHeader)
	}
	sum, err := hex.DecodeString(got)
	if err != nil {
		return fmt.Errorf("%w: the signature is not hexadecimal", ErrSignature)
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	if !hmac.Equal(sum, mac.Sum(nil)) {
		return fmt.Errorf("%w: it does not match the body", ErrSignature)
	}
	return nil
}

// ParseWebhook decodes the payload of an event, named by the
// X-GitHub-Event header, into *PingEvent, *PullRequestEvent, *PushEvent,
// *InstallationEvent or *InstallationRepositoriesEvent. Other events give
// ErrUnhandledEvent. Verify the signature first: the payload is trusted
// once it is.
func ParseWebhook(event string, payload []byte) (any, error) {
	var v any
	switch event {
	case EventPing:
		v = new(PingEvent)
	case EventPullRequest:
		v = new(PullRequestEvent)
	case EventPush:
		v = new(PushEvent)
	case EventInstallation:
		v = new(InstallationEvent)
	case EventInstallationRepositories:
		v = new(InstallationRepositoriesEvent)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnhandledEvent, event)
	}
	if err := json.Unmarshal(payload, v); err != nil {
		return nil, fmt.Errorf("github: %s payload: %w", event, err)
	}
	return v, nil
}
