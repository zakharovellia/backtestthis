// Package templates implements the instrument template API over the
// symbol catalog.
package templates

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Instrument is one template entry: a symbol pinned to an exchange. The
// stored exchange code is the catalog's canonical spelling.
type Instrument struct {
	Symbol   string `json:"symbol"`
	Exchange string `json:"exchange"`
}

// Template is a row of backtestthis.instrument_templates. A nil UserID
// marks a system template.
type Template struct {
	ID          uuid.UUID
	UserID      *uuid.UUID
	Name        string
	Instruments []Instrument
	IsSystem    bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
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

// CreateInput is the body of POST /api/CreateInstrumentTemplate.
type CreateInput struct {
	Name        string       `json:"name"`
	Instruments []Instrument `json:"instruments"`
}

// UpdateInput carries the partial-update fields of PUT
// /api/UpdateInstrumentTemplate.
type UpdateInput struct {
	ID          uuid.UUID              `json:"id"`
	Name        Optional[string]       `json:"name" presence:"optional"`
	Instruments Optional[[]Instrument] `json:"instruments" presence:"optional"`
}
