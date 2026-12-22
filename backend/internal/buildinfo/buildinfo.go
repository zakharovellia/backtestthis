// Package buildinfo holds release metadata baked into the binary via -ldflags.
package buildinfo

import "time"

var (
	Version   = "dev"
	Commit    = ""
	BuiltAt   = ""
	StartedAt = time.Now().UTC().Format(time.RFC3339)
)

// Info is the JSON payload exposed by /health.
type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit,omitempty"`
	BuiltAt   string `json:"built_at,omitempty"`
	StartedAt string `json:"started_at"`
}

// Snapshot returns the current process build and start metadata.
func Snapshot() Info {
	v := Version
	if v == "" {
		v = "dev"
	}
	return Info{
		Version:   v,
		Commit:    Commit,
		BuiltAt:   BuiltAt,
		StartedAt: StartedAt,
	}
}
