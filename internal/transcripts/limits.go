package transcripts

const (
	// MaxBodyBytes is the whole-request-body cap (PRD §4), enforced by the
	// HTTP handler via http.MaxBytesReader before ParseCreateInput ever runs.
	MaxBodyBytes = 256 * 1024

	// MaxMessageContentBytes is the per-message content cap (PRD §4).
	MaxMessageContentBytes = 100 * 1024

	// MaxMetadataBytes is our own cap, since PRD §4 says metadata is
	// "size-capped" without giving a number. Kept well under MaxBodyBytes
	// so metadata can't crowd out the budget meant for message content.
	MaxMetadataBytes = 16 * 1024

	// MaxRoleBytes isn't PRD-specified either; a small sanity bound since
	// nothing else constrains role once content has its own cap.
	MaxRoleBytes = 64

	// MaxUserIDBytes isn't PRD-specified either; a small sanity bound
	// mirroring MaxRoleBytes.
	MaxUserIDBytes = 128
)
