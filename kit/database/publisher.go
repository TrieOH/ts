package database

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/TrieOH/ts/kit/telemetry"
)

// Publisher sends what changed on one Postgres channel, as JSON, to whoever
// listens with Notifier.Subscribe. It is best effort: a failure is logged, and
// never fails what changed.
type Publisher struct {
	Channel string
	To      interface {
		Notify(ctx context.Context, channel, payload string) error
	}
}

func (p Publisher) Publish(ctx context.Context, change any) {
	raw, err := json.Marshal(change)
	if err == nil {
		err = p.To.Notify(ctx, p.Channel, string(raw))
	}
	if err != nil {
		telemetry.Log().ErrorContext(ctx, "failed to publish a change",
			slog.String("channel", p.Channel), slog.String("payload", string(raw)), telemetry.Err(err))
	}
}
