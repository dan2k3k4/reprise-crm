package server

import (
	"context"

	"github.com/dan2k3k4/reprise-crm/internal/store"
)

// StubSend replaces opening LinkedIn or Gmail during a test.
func StubSend(f func(context.Context, *store.Row) error) (restore func()) {
	old := handOver
	handOver = func(ctx context.Context, r *store.Row, _ string) error { return f(ctx, r) }
	return func() { handOver = old }
}

// StubConnect replaces adding reprise to Claude during a test.
func StubConnect(f func(app string) error) (restore func()) {
	old := connectors
	connectors = map[string]func(context.Context) error{}
	for app := range old {
		connectors[app] = func(context.Context) error { return f(app) }
	}
	return func() { connectors = old }
}

// StubAskClaude replaces copying and opening Claude Desktop during a test.
func StubAskClaude(f func(request string) error) (restore func()) {
	old := askClaude
	askClaude = func(_ context.Context, request string) error { return f(request) }
	return func() { askClaude = old }
}
