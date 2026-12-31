package core

import (
	"context"
	"time"
)

// AppInvocationBucketWidth is the time resolution of persisted per-app
// request statistics.
const AppInvocationBucketWidth = 5 * time.Minute

// AppInvocationWriter identifies the process publishing statistics. Every
// stored row has exactly one writer, so a writer can overwrite its own rows
// with cumulative values and no two processes ever update the same row.
// BootID is unique per process start, so a restarted instance cannot overwrite
// the rows its previous process wrote.
type AppInvocationWriter struct {
	InstanceID string
	BootID     string
}

// AppInvocationBucket is one writer's request tally for one app operation in
// one time bucket.
type AppInvocationBucket struct {
	Provider    string
	Operation   string
	Start       time.Time
	Requests    int64
	Errors      int64
	DurationSum time.Duration
}

// AppRecentInvocation is the privacy-safe summary of one completed request.
type AppRecentInvocation struct {
	ID        uint64
	Operation string
	Failed    bool
	Status    int
	Duration  time.Duration
	Timestamp time.Time
}

// AppInvocationOperationSummary is the fleet-wide tally of one operation.
type AppInvocationOperationSummary struct {
	Operation   string
	Requests    int64
	Errors      int64
	DurationSum time.Duration
}

// AppInvocationSummary is the fleet-wide view of one app over a window.
type AppInvocationSummary struct {
	// Since is the start of the first bucket the summary covers.
	Since       time.Time
	Requests    int64
	Errors      int64
	DurationSum time.Duration
	Operations  []AppInvocationOperationSummary
	// Recent is merged across servers, newest first.
	Recent []AppRecentInvocation
	// Instances is how many distinct servers recorded requests in the window.
	Instances int
}

// AppInvocationStatsSink persists statistics published by one process.
type AppInvocationStatsSink interface {
	WriteBuckets(ctx context.Context, writer AppInvocationWriter, buckets []AppInvocationBucket) error
	WriteRecent(ctx context.Context, writer AppInvocationWriter, provider string, records []AppRecentInvocation) error
	// PruneBefore deletes statistics last written before cutoff and returns
	// how many rows it removed.
	PruneBefore(ctx context.Context, cutoff time.Time) (int, error)
}

// AppInvocationStatsSource reads statistics published by every process.
type AppInvocationStatsSource interface {
	AppInvocationStats(ctx context.Context, provider string, since time.Time, recentLimit int) (AppInvocationSummary, error)
}
