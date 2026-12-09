package server

import (
	"context"

	"github.com/dan2k3k4/reprise-crm/internal/store"
)

// StubSend replaces opening LinkedIn or Gmail during a test.
func StubSend(f func(context.Context, *store.Row) error) (restore func()) {
	old := handOver
	handOver = f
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
