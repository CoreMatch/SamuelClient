package services

import "context"

// Per-file download receipts (spec 0012 §7 E1.2).
//
// A download task has to tell the user what actually happened to every file it
// touched, because "the install succeeded" hides three different outcomes: the
// bytes were fetched, the file was already good on disk, or the file was
// present but the manifest could not vouch for it and was left alone. The
// action recorded here is the single place that distinction becomes visible.
type ArtifactAction string

const (
	// ArtifactDownloaded: bytes were fetched, verified and published.
	ArtifactDownloaded ArtifactAction = "downloaded"
	// ArtifactCached: the file on disk already satisfied the manifest, so the
	// network was not touched.
	ArtifactCached ArtifactAction = "cached"
	// ArtifactReplaced: the file on disk was proven wrong by its manifest hash
	// and was overwritten by a verified download.
	ArtifactReplaced ArtifactAction = "replaced"
	// ArtifactUnverifiable: the file is on disk and was accepted, but the
	// manifest carries no usable length or SHA-1, so it was never checked.
	ArtifactUnverifiable ArtifactAction = "unverifiable"
)

// ArtifactReceipt is the record of one file a download task decided about.
// Hash is the manifest value that judged the file, empty when the manifest had
// none; it is never a hash the launcher invented.
type ArtifactReceipt struct {
	Path   string         `json:"path"`
	Name   string         `json:"name"`
	Size   int64          `json:"size"`
	Hash   string         `json:"hash,omitempty"`
	Action ArtifactAction `json:"action"`
}

type receiptRecorder struct {
	fn func(ArtifactReceipt)
}

type receiptsKey struct{}

// WithArtifactReceipts returns a context that collects one receipt per file the
// download path decides about. Passing it through the context keeps the
// existing service signatures intact, which matters because every install
// entry point already threads a context down to the download primitives.
//
// The callback runs on the goroutine that made the decision, so library
// workers and asset workers call it concurrently; the recorder supplied here
// is expected to lock. Concurrent installs are handled by nesting: the outer
// recorder is restored when the inner task finishes.
func WithArtifactReceipts(ctx context.Context, fn func(ArtifactReceipt)) context.Context {
	if fn == nil {
		return ctx
	}
	if outer, ok := ctx.Value(receiptsKey{}).(*receiptRecorder); ok && outer != nil {
		return context.WithValue(ctx, receiptsKey{}, &receiptRecorder{fn: func(r ArtifactReceipt) {
			fn(r)
			outer.fn(r)
		}})
	}
	return context.WithValue(ctx, receiptsKey{}, &receiptRecorder{fn: fn})
}

// recordArtifact hands one receipt to the context recorder, if a task is
// listening. Callers must not report the absence of a file as a receipt: only
// files the task actually reached a decision about are listed.
func recordArtifact(ctx context.Context, receipt ArtifactReceipt) {
	rec, ok := ctx.Value(receiptsKey{}).(*receiptRecorder)
	if !ok || rec == nil {
		return
	}
	rec.fn(receipt)
}
