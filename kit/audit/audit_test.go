package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TrieOH/ts/kit/audit"
	"github.com/TrieOH/ts/kit/database"
	libjobs "github.com/TrieOH/ts/kit/jobs"
	"github.com/TrieOH/ts/kit/telemetry"
)

type entry struct {
	ID     string `json:"id"`
	IP     string `json:"ip"`
	Failed bool   `json:"failed"`
}

func (e entry) LogValue() slog.Value { return slog.GroupValue(slog.String("entry_id", e.ID)) }

// world is a Log whose database and queue are functions.
type world struct {
	log    *audit.Log[string, entry]
	insert func(ctx context.Context) error
	queue  error
	wrote  []entry
	queued []libjobs.Job
}

func (w *world) Enqueue(_ context.Context, job libjobs.Job) error {
	w.queued = append(w.queued, job)
	return w.queue
}

var (
	errDown    = errors.New("down")
	errUnknown = errors.New("unknown event")
)

// logFile is where the kit's logger, which keeps the first os.Stderr it sees,
// writes during these tests.
var logFile string

func TestMain(m *testing.M) {
	file, err := os.CreateTemp("", "audit-log-")
	if err != nil {
		panic(err)
	}
	logFile = file.Name()
	stderr := os.Stderr
	os.Stderr = file
	telemetry.Init()
	os.Stderr = stderr
	code := m.Run()
	_ = os.Remove(logFile)
	os.Exit(code)
}

func newWorld() *world {
	w := &world{insert: func(ctx context.Context) error { return ctx.Err() }}
	w.log = &audit.Log[string, entry]{
		Entry: func(_ context.Context, event string, failed bool) (entry, error) {
			if event == "" {
				return entry{}, errUnknown
			}
			return entry{ID: event, IP: "203.0.113.7", Failed: failed}, nil
		},
		Insert: func(ctx context.Context, e entry) error {
			err := w.insert(ctx)
			if err == nil {
				w.wrote = append(w.wrote, e)
			}
			return err
		},
		Queue: w,
	}
	return w
}

func inTx(ctx context.Context) context.Context {
	return context.WithValue(ctx, database.TxKeyValue, "a transaction")
}

func TestRecordNeedsATransactionAndReportsFailure(t *testing.T) {
	w := newWorld()
	err := w.log.Record(t.Context(), "sale")
	if err == nil || !strings.Contains(err.Error(), "outside a transaction") || !strings.Contains(err.Error(), "sale") || len(w.wrote) != 0 {
		t.Fatalf("outside a transaction: err = %v, wrote %v", err, w.wrote)
	}
	err = w.log.Record(inTx(t.Context()), "sale")
	if err != nil || len(w.wrote) != 1 || w.wrote[0].Failed {
		t.Fatalf("err = %v, wrote %v", err, w.wrote)
	}
	err = w.log.Record(inTx(t.Context()), "")
	if !errors.Is(err, errUnknown) {
		t.Fatalf("err = %v, want the event's", err)
	}
	w.insert = func(context.Context) error { return errDown }
	err = w.log.Record(inTx(t.Context()), "sale")
	if !errors.Is(err, errDown) || strings.Contains(err.Error(), "203.0.113.7") || len(w.queued) != 0 {
		t.Fatalf("err = %v, queued %v; want the write's error, without the IP, and no job", err, w.queued)
	}
}

func TestObserveOutlivesTheRequestAndItsTransaction(t *testing.T) {
	w := newWorld()
	w.insert = func(ctx context.Context) error {
		if ctx.Value(database.TxKeyValue) != nil {
			t.Error("wrote on the caller's transaction")
		}
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(inTx(t.Context()))
	cancel()
	w.log.Observe(ctx, "login")
	if len(w.wrote) != 1 || w.wrote[0].Failed || len(w.queued) != 0 {
		t.Fatalf("wrote %v, queued %v", w.wrote, w.queued)
	}
}

func TestFailedIf(t *testing.T) {
	w := newWorld()
	w.log.FailedIf(t.Context(), nil, "login")
	if len(w.wrote) != 0 {
		t.Fatalf("wrote %v for what went through", w.wrote)
	}
	w.log.FailedIf(t.Context(), errDown, "login")
	if len(w.wrote) != 1 || !w.wrote[0].Failed {
		t.Fatalf("wrote %v, want one that failed", w.wrote)
	}
}

func TestObserveHandsAFailedWriteToAJob(t *testing.T) {
	for name, insert := range map[string]func(context.Context) error{
		"failing": func(context.Context) error { return errDown },
		"hanging": func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld()
				w.insert = insert
				start := time.Now()
				w.log.Observe(t.Context(), "login")
				if took := time.Since(start); took > 300*time.Millisecond {
					t.Errorf("held the caller up for %s", took)
				}
				if len(w.queued) != 1 {
					t.Fatalf("got %d jobs, want 1", len(w.queued))
				}
				// The job writes the same entry once the database is back.
				env, err := libjobs.Encode(t.Context(), w.queued[0])
				if err != nil {
					t.Fatal(err)
				}
				w.insert = func(context.Context) error { return nil }
				reg, err := libjobs.Collect([]libjobs.Lister{w.log})
				if err != nil {
					t.Fatal(err)
				}
				err = reg.Dispatch(t.Context(), env)
				if err != nil || len(w.wrote) != 1 || w.wrote[0] != (entry{ID: "login", IP: "203.0.113.7"}) {
					t.Fatalf("err = %v, wrote %v", err, w.wrote)
				}
			})
		})
	}
}

// A lost entry leaves its ids in the logs, and nothing else of it.
func TestALostEntryIsLogged(t *testing.T) {
	w := newWorld()
	w.insert, w.queue = func(context.Context) error { return errDown }, errors.New("queue full")
	w.log.Observe(t.Context(), "lost-login")
	raw, err := os.ReadFile(logFile) //nolint:gosec // our own temp file
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	last := lines[len(lines)-1]
	var line map[string]any
	err = json.Unmarshal([]byte(last), &line)
	if err != nil {
		t.Fatalf("%v: %s", err, last)
	}
	if line["msg"] != "audit entry lost" || line["level"] != "ERROR" || line["entry_id"] != "lost-login" || strings.Contains(last, "203.0.113.7") {
		t.Errorf("logged %s", last)
	}
}

func TestNilLogRecordsNothing(t *testing.T) {
	var log *audit.Log[string, entry]
	log.Observe(t.Context(), "login")
	log.FailedIf(t.Context(), errDown, "login")
	err := log.Record(t.Context(), "sale")
	if err != nil {
		t.Fatal(err)
	}
}

// db is a Transactor whose transactions only mark the context.
type db struct{}

func (db) WithTx(ctx context.Context, fn func(context.Context) error) error { return fn(inTx(ctx)) }

func TestChangeRecordsWhatHappened(t *testing.T) {
	w := newWorld()
	event := ""
	err := w.log.Change(t.Context(), db{}, &event, func(context.Context) error {
		event = "sale" // known only once it's made
		return nil
	})
	if err != nil || len(w.wrote) != 1 || w.wrote[0].ID != "sale" || w.wrote[0].Failed {
		t.Fatalf("a change: err = %v, wrote %v", err, w.wrote)
	}

	w = newWorld()
	err = w.log.Change(t.Context(), db{}, &event, func(context.Context) error { return errDown })
	if !errors.Is(err, errDown) || len(w.wrote) != 1 || !w.wrote[0].Failed {
		t.Fatalf("a failed change: err = %v, wrote %v; want its error and a failed entry", err, w.wrote)
	}

	// The change goes through only with its entry.
	w = newWorld()
	w.insert = func(ctx context.Context) error {
		if ctx.Value(database.TxKeyValue) != nil {
			return errDown
		}
		return nil
	}
	err = w.log.Change(t.Context(), db{}, &event, func(context.Context) error { return nil })
	if !errors.Is(err, errDown) || len(w.wrote) != 1 || !w.wrote[0].Failed {
		t.Fatalf("an entry that can't be written: err = %v, wrote %v", err, w.wrote)
	}

	var none *audit.Log[string, entry]
	ran := false
	err = none.Change(t.Context(), db{}, &event, func(context.Context) error { ran = true; return nil })
	if err != nil || !ran {
		t.Fatalf("without a log: err = %v, ran = %v", err, ran)
	}
}
