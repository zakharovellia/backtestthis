// Package notes implements the trading session notes API.
package notes

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Note is a row of backtestthis.session_notes. DayType is read-only: the
// API exposes it but never writes it.
type Note struct {
	ID           uuid.UUID
	NoteDate     string
	Symbol       *string
	AuthorUserID uuid.UUID
	Author       string
	NoteText     string
	Tags         []string
	Rating       *int
	DayType      *string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Optional carries one JSON field's three states: absent, null, or a
// value. Absence leaves the stored value untouched.
type Optional[T any] struct {
	value   T
	present bool
	null    bool
}

// UnmarshalJSON records presence and nullness before decoding the value.
func (o *Optional[T]) UnmarshalJSON(data []byte) error {
	o.present = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.null = true
		return nil
	}
	return json.Unmarshal(data, &o.value)
}

// Provided reports whether the field arrived in the payload.
func (o Optional[T]) Provided() bool { return o.present }

// IsNull reports whether the field arrived as null.
func (o Optional[T]) IsNull() bool { return o.null }

// Value returns the decoded field value.
func (o Optional[T]) Value() T { return o.value }

// valueIfSet returns the field value when it arrived as a non-null value.
func valueIfSet[T any](o Optional[T]) (T, bool) {
	if o.Provided() && !o.IsNull() {
		return o.Value(), true
	}
	var zero T
	return zero, false
}

// CreateInput is the body of POST /api/CreateSessionNote. The posted
// author is ignored: the note is authored by the actor's login.
type CreateInput struct {
	NoteDate string             `json:"note_date"`
	Symbol   Optional[string]   `json:"symbol" presence:"optional"`
	NoteText string             `json:"note_text"`
	Tags     Optional[[]string] `json:"tags" presence:"optional"`
	Rating   Optional[int]      `json:"rating" presence:"optional"`
}

// UpdateInput carries the partial-update fields of PUT
// /api/UpdateSessionNote. note_date and symbol are immutable: a value
// that differs from the stored one answers 422, the same value is
// accepted and ignored.
type UpdateInput struct {
	ID       uuid.UUID          `json:"id"`
	NoteDate Optional[string]   `json:"note_date" presence:"optional"`
	Symbol   Optional[string]   `json:"symbol" presence:"optional"`
	NoteText Optional[string]   `json:"note_text" presence:"optional"`
	Tags     Optional[[]string] `json:"tags" presence:"optional"`
	Rating   Optional[int]      `json:"rating" presence:"optional"`
}
