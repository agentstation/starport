package inference

// A video generation outlives the request that starts it, so it carries two
// canonical shapes rather than one. VideoJobRequest is what a caller submits.
// VideoJob is what the same caller reads back, once or many times, from an
// identifier Starport issued.
//
// Neither shape names a provider job. The record in internal/jobs holds that
// identifier and never hands it out, and a canonical type that carried it
// would put it one encoder away from a response body.

// VideoJobRequest is one canonical request to generate a video.
type VideoJobRequest struct {
	// Model is the catalog model identifier the caller asked for.
	Model string
	// Prompt describes the video to generate.
	Prompt string
	// NegativePrompt describes what to keep out of the result.
	NegativePrompt string
	// Size is the requested frame size, such as "1280x720".
	Size string
	// Seconds is the requested duration. It is a string because the two
	// published surfaces both send it as one, and a number would force a
	// guess at the unit.
	Seconds string
	// Seed makes a generation repeatable. It is a pointer because zero is a
	// seed a caller may ask for.
	Seed *int64
}

// Clone returns a copy that shares nothing with the original.
func (r VideoJobRequest) Clone() VideoJobRequest {
	copied := r
	if r.Seed != nil {
		seed := *r.Seed
		copied.Seed = &seed
	}
	return copied
}

// VideoJob is the canonical answer a caller reads about one job it submitted.
type VideoJob struct {
	// AssetStatus reports retrieval state without a provider URL.
	AssetStatus string
	// ReconciliationStatus identifies unresolved billing without private evidence.
	ReconciliationStatus string
	// PollingStatus reports paused automatic polling without changing provider state.
	PollingStatus string
	// SubmissionStatus reports unconfirmed provider acceptance separately from state.
	SubmissionStatus string
	// OwnerDeadlineUnix is when the worker that dispatched an unconfirmed
	// submission can no longer record the provider answer. It is zero once the
	// submission is confirmed or when the record holds no deadline.
	OwnerDeadlineUnix int64
	// OwnerDeadlineStatus says if OwnerDeadlineUnix has passed. It states
	// nothing about provider acceptance, success, failure, or billing.
	OwnerDeadlineStatus string
	// ID is the Starport job identifier, and the only identifier a caller ever
	// sees for this work.
	ID string
	// Model is the catalog model identifier the job runs.
	Model string
	// Provider names who is running the work. A chat answer already reports
	// this, so a job answer reports it too.
	Provider string
	// State is the canonical job state word.
	State string
	// Reason states why a failed job produced no asset. It is empty for every
	// other state.
	Reason string
	// CreatedUnix is when Starport recorded the job.
	CreatedUnix int64
	// CompletedUnix is when the job reached a terminal state, or zero while it
	// has not.
	CompletedUnix int64
	// ExpiresUnix is when the retention window on the stored asset ends. It is
	// zero when this gateway holds no bytes for the job, which covers every job
	// that has not finished and every finished one whose bytes already went.
	//
	// A caller reads it to tell a video it can still fetch from one it cannot.
	// Without it the only way to ask is to fetch and read the refusal, which
	// spends a request per job to learn that a list of jobs is unplayable.
	ExpiresUnix int64
}

// Clone returns a copy that shares nothing with the original.
func (j VideoJob) Clone() VideoJob { return j }
