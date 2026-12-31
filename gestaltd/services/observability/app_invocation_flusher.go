package observability

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/valon-technologies/gestalt/server/core"
)

// AppInvocationFlusherConfig configures NewAppInvocationFlusher.
type AppInvocationFlusherConfig struct {
	Accumulator *AppInvocationAccumulator
	// Recent supplies each app's most recent invocations.
	Recent InvocationRecordReader
	Sink   core.AppInvocationStatsSink
	Writer core.AppInvocationWriter
	// Interval defaults to DefaultAppInvocationFlushInterval.
	Interval time.Duration
	// Retention defaults to DefaultAppInvocationRetention.
	Retention time.Duration
	Now       func() time.Time
}

// AppInvocationFlusher publishes this process's request statistics to the
// shared store so any server can answer for the whole fleet, and prunes the
// store's expired rows.
type AppInvocationFlusher struct {
	accumulator *AppInvocationAccumulator
	recent      InvocationRecordReader
	sink        core.AppInvocationStatsSink
	writer      core.AppInvocationWriter
	interval    time.Duration
	retention   time.Duration
	now         func() time.Time

	startOnce sync.Once
	stopOnce  sync.Once
	cancel    context.CancelFunc
	done      chan struct{}
	passMu    sync.Mutex
	nextPrune time.Time
}

func NewAppInvocationFlusher(cfg AppInvocationFlusherConfig) *AppInvocationFlusher {
	f := &AppInvocationFlusher{
		accumulator: cfg.Accumulator,
		recent:      cfg.Recent,
		sink:        cfg.Sink,
		writer:      cfg.Writer,
		interval:    cfg.Interval,
		retention:   cfg.Retention,
		now:         cfg.Now,
	}
	if f.interval <= 0 {
		f.interval = DefaultAppInvocationFlushInterval
	}
	if f.retention <= 0 {
		f.retention = DefaultAppInvocationRetention
	}
	if f.now == nil {
		f.now = time.Now
	}
	return f
}

func (f *AppInvocationFlusher) configured() bool {
	return f != nil && f.accumulator != nil && f.sink != nil
}

// Start begins flushing on an interval until ctx is cancelled or Stop is called.
func (f *AppInvocationFlusher) Start(ctx context.Context) {
	if !f.configured() {
		return
	}
	f.startOnce.Do(func() {
		loopCtx, cancel := context.WithCancel(ctx)
		f.cancel = cancel
		f.done = make(chan struct{})
		go func() {
			defer close(f.done)
			ticker := time.NewTicker(f.interval)
			defer ticker.Stop()
			for {
				select {
				case <-loopCtx.Done():
					return
				case <-ticker.C:
					if err := f.FlushOnce(loopCtx); err != nil && loopCtx.Err() == nil {
						slog.Warn("app invocation stats flush failed", "instance_id", f.writer.InstanceID, "error", err)
					}
					f.PruneIfDue(loopCtx)
				}
			}
		}()
	})
}

// Stop ends the loop and publishes whatever is still pending.
func (f *AppInvocationFlusher) Stop() {
	if f == nil {
		return
	}
	f.stopOnce.Do(func() {
		if f.cancel != nil {
			f.cancel()
			<-f.done
		}
		ctx, cancel := context.WithTimeout(context.Background(), f.interval)
		defer cancel()
		if err := f.FlushOnce(ctx); err != nil {
			slog.Warn("app invocation stats final flush failed", "instance_id", f.writer.InstanceID, "error", err)
		}
	})
}

// FlushOnce publishes the changes since the last successful flush. A failed
// flush leaves the changes pending, and because rows hold cumulative values
// the next flush repairs it without double counting.
func (f *AppInvocationFlusher) FlushOnce(ctx context.Context) error {
	if !f.configured() {
		return fmt.Errorf("app invocation flusher is not configured")
	}
	f.passMu.Lock()
	defer f.passMu.Unlock()

	pending := f.accumulator.Pending()
	if len(pending.Buckets) > 0 {
		if err := f.sink.WriteBuckets(ctx, f.writer, pending.Buckets); err != nil {
			return fmt.Errorf("write buckets: %w", err)
		}
	}
	if f.recent != nil {
		for _, provider := range pending.RecentProviders {
			records := f.recent.RecentInvocations(provider, DefaultAppInvocationRecentLimit)
			if err := f.sink.WriteRecent(ctx, f.writer, provider, recentInvocationsForStore(records)); err != nil {
				return fmt.Errorf("write recent invocations for %q: %w", provider, err)
			}
		}
	}
	f.accumulator.Commit(pending)
	return nil
}

// PruneIfDue deletes expired rows at most once per quarter of the retention
// period. It is separate from publishing: a prune failure never marks a
// successful flush as failed, and the schedule only advances once a prune
// succeeds, so a failed one is retried on the next tick.
func (f *AppInvocationFlusher) PruneIfDue(ctx context.Context) {
	if !f.configured() {
		return
	}
	now := f.now()
	f.passMu.Lock()
	due := f.nextPrune.IsZero() || !now.Before(f.nextPrune)
	f.passMu.Unlock()
	if !due {
		return
	}
	pruned, err := f.sink.PruneBefore(ctx, now.Add(-f.retention))
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("app invocation stats prune failed", "instance_id", f.writer.InstanceID, "error", err)
		}
		return
	}
	f.passMu.Lock()
	f.nextPrune = now.Add(f.retention / 4)
	f.passMu.Unlock()
	if pruned > 0 {
		slog.Info("pruned expired app invocation stats", "instance_id", f.writer.InstanceID, "rows", pruned)
	}
}

func recentInvocationsForStore(records []InvocationRecord) []core.AppRecentInvocation {
	out := make([]core.AppRecentInvocation, 0, len(records))
	for _, record := range records {
		out = append(out, core.AppRecentInvocation{
			ID:        record.ID,
			Operation: record.Operation,
			Failed:    record.Outcome == InvocationFailed,
			Status:    record.Status,
			Duration:  record.Duration,
			Timestamp: record.Timestamp,
		})
	}
	return out
}
