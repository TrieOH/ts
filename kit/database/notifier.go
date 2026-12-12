package database

import (
	"context"
	"sync"
	"time"

	"github.com/TrieOH/ts/kit/telemetry"

	"github.com/jackc/pgx/v5"
)

// Notifier is a LISTEN/NOTIFY bridge on a dedicated PostgreSQL connection.
// The connection pool cannot LISTEN directly (notifications arrive on the
// connection that issued LISTEN and would be lost in a pool), so the
// notifier owns one long-lived pgx.Conn for subscribing and reconnects it
// with backoff when it drops.
//
// Publishers (checkout, expiry, webhook receiver) call Notify — cheap,
// fire-and-forget, no listener required. Subscribers (SSE relay, WS hub,
// splits 6) call Subscribe with a handler; multiple handlers may register
// for the same channel, each is invoked with the notification payload.
type Notifier struct {
	dsn string

	mu        sync.Mutex
	listeners map[string][]func(payload string)
	// stopWait cancels the current wait on the dedicated listen connection;
	// nil while not waiting. Only the listen goroutine touches the
	// connection itself (a pgx.Conn is not safe for concurrent use), so
	// Close and DropListenConn cancel the wait instead of closing it.
	stopWait  context.CancelFunc
	started   bool
	closeCh   chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

// NewNotifier builds a notifier from a Postgres DSN. No connection is made
// until the first Subscribe.
func NewNotifier(dsn string) *Notifier {
	return &Notifier{
		dsn:       dsn,
		listeners: make(map[string][]func(payload string)),
		closeCh:   make(chan struct{}),
	}
}

// Notify publishes a payload on a channel (SELECT pg_notify). Fire-and-
// forget: the payload is dropped if no connection is listening right now —
// exactly the semantics the store needs (stock deltas re-read from the DB,
// so a missed notification is just a stale snapshot, never data loss).
func (n *Notifier) Notify(ctx context.Context, channel, payload string) error {
	conn, err := pgx.Connect(ctx, n.dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()

	_, err = conn.Exec(ctx, "SELECT pg_notify($1, $2)", channel, payload)
	return err
}

// Subscribe registers a handler for a channel and ensures the listen
// connection is running (started lazily on first subscribe). The handler is
// invoked synchronously on the listen goroutine — keep it cheap.
func (n *Notifier) Subscribe(channel string, handler func(payload string)) {
	n.mu.Lock()
	n.listeners[channel] = append(n.listeners[channel], handler)
	if !n.started {
		n.started = true
		n.wg.Add(1)
		go n.run()
	}
	n.mu.Unlock()
}

// Close stops the listen loop and closes the dedicated connection. Idempotent.
func (n *Notifier) Close() {
	n.closeOnce.Do(func() { close(n.closeCh) })
	n.cancelWait()
	n.wg.Wait()
}

// cancelWait ends the current wait, if any; the listen loop then closes the
// connection itself.
func (n *Notifier) cancelWait() {
	n.mu.Lock()
	stop := n.stopWait
	n.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// DropListenConn force-closes the dedicated LISTEN connection so the
// reconnect loop re-establishes it. Test-only: simulates a network blip or
// server restart. Safe to call when the connection is already gone.
func (n *Notifier) DropListenConn() {
	n.cancelWait()
}

// run owns the listen loop: connect, LISTEN every subscribed channel, then
// wait for notifications; on any error, reconnect with backoff. The loop
// exits when Close closes closeCh.
func (n *Notifier) run() {
	defer n.wg.Done()

	backoff := 100 * time.Millisecond
	for {
		select {
		case <-n.closeCh:
			return
		default:
		}

		conn, err := n.connectAndListen()
		if err != nil {
			telemetry.Log().WarnContext(context.Background(), "notifier: listen connect failed", telemetry.Err(err))
			if !sleepCtx(n.closeCh, backoff) {
				return
			}
			backoff = min(backoff*2, 5*time.Second)
			continue
		}
		backoff = 100 * time.Millisecond // reset after a successful connect

		waitCtx, stop := context.WithCancel(context.Background())
		n.mu.Lock()
		n.stopWait = stop
		n.mu.Unlock()
		// Close may have run before stopWait was set: don't start waiting.
		select {
		case <-n.closeCh:
			stop()
		default:
		}

		err = n.waitForNotifications(waitCtx, conn)
		_ = conn.Close(context.Background())

		n.mu.Lock()
		n.stopWait = nil
		n.mu.Unlock()
		stopped := waitCtx.Err() != nil
		stop()

		// waitForNotifications only returns on an error; warn unless the
		// wait was cancelled on purpose (Close or DropListenConn).
		if !stopped {
			telemetry.Log().WarnContext(context.Background(), "notifier: listen loop dropped", telemetry.Err(err))
		}
		if !sleepCtx(n.closeCh, backoff) {
			return
		}
	}
}

// connectAndListen opens the dedicated connection and LISTENs every channel
// that currently has subscribers.
func (n *Notifier) connectAndListen() (*pgx.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, n.dsn)
	if err != nil {
		return nil, err
	}

	n.mu.Lock()
	channels := make([]string, 0, len(n.listeners))
	for ch := range n.listeners {
		channels = append(channels, ch)
	}
	n.mu.Unlock()

	for _, ch := range channels {
		_, err := conn.Exec(ctx, "LISTEN "+ch)
		if err != nil {
			_ = conn.Close(context.Background())
			return nil, err
		}
	}
	return conn, nil
}

// waitForNotifications blocks until the connection drops or closes, fanning
// each notification out to the channel's handlers.
func (n *Notifier) waitForNotifications(ctx context.Context, conn *pgx.Conn) error {
	for {
		notification, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		n.mu.Lock()
		handlers := append([]func(string){}, n.listeners[notification.Channel]...)
		n.mu.Unlock()
		for _, h := range handlers {
			h(notification.Payload)
		}
	}
}

func sleepCtx(done <-chan struct{}, d time.Duration) bool {
	select {
	case <-done:
		return false
	case <-time.After(d):
		return true
	}
}
