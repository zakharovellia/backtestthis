// Package web holds the HTTP plumbing shared by backend modules: JSON body
// decoding with presence validation, error rendering, second-precision
// timestamps, and the exact-match router.
package web

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"time"
)

// Timestamp marshals a point in time as UTC RFC3339 with second precision.
type Timestamp time.Time

// MarshalJSON renders the timestamp the API contract promises.
func (t Timestamp) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Time(t).UTC().Format(time.RFC3339))
}

// MaxBodyBytes is the default request body limit for JSON endpoints.
const MaxBodyBytes = 2 << 20

type errorBody struct {
	Detail string `json:"detail"`
}

// WriteJSON renders v as a JSON response.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Error renders the standard {"detail": ...} error body.
func Error(w http.ResponseWriter, status int, detail string) {
	WriteJSON(w, status, errorBody{Detail: detail})
}

// ReadJSON decodes a JSON request body into dst with the default 2 MiB
// limit. It answers the request itself and reports false when the body
// breaks the contract: a missing or non-JSON Content-Type (415), a body
// over the limit (413), broken syntax (400), a payload that does not
// deserialize (422), or a missing or null required field (422). True means
// dst is filled and required fields are present.
func ReadJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return ReadJSONLimit(w, r, dst, MaxBodyBytes)
}

// ReadJSONLimit is ReadJSON with a per-route body limit. The 413 detail
// names the route's limit in MiB.
func ReadJSONLimit(w http.ResponseWriter, r *http.Request, dst any, limitBytes int64) bool {
	_, ok := ReadJSONFields(w, r, dst, limitBytes)
	return ok
}

// ReadJSONFields is ReadJSONLimit that also returns the raw top-level
// fields of the body, for tri-state inputs that distinguish an absent
// key from an explicit null. False means the request was answered with
// an error itself.
func ReadJSONFields(w http.ResponseWriter, r *http.Request, dst any, limitBytes int64) (map[string]json.RawMessage, bool) {
	if mediaType(r.Header.Get("Content-Type")) != "application/json" {
		Error(w, http.StatusUnsupportedMediaType, "Ожидается Content-Type: application/json")
		return nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limitBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			Error(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Тело запроса больше %d МиБ", limitBytes>>20))
		} else {
			Error(w, http.StatusBadRequest, "Не удалось прочитать тело запроса")
		}
		return nil, false
	}
	if err := json.Unmarshal(data, dst); err != nil {
		var syntaxErr *json.SyntaxError
		if errors.As(err, &syntaxErr) || errors.Is(err, io.ErrUnexpectedEOF) {
			Error(w, http.StatusBadRequest, "Не удалось разобрать тело запроса")
		} else {
			Error(w, http.StatusUnprocessableEntity, "Failed to deserialize body: "+err.Error())
		}
		return nil, false
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		Error(w, http.StatusBadRequest, "Не удалось разобрать тело запроса")
		return nil, false
	}
	if err := checkPresence(reflect.ValueOf(dst).Elem(), raw, ""); err != nil {
		Error(w, http.StatusUnprocessableEntity, "Failed to deserialize body: "+err.Error())
		return nil, false
	}
	return raw, true
}

// mediaType strips parameters and case from a Content-Type header value.
func mediaType(header string) string {
	ct, _, _ := strings.Cut(header, ";")
	return strings.ToLower(strings.TrimSpace(ct))
}

var (
	marshalerType     = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	textMarshalerType = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()
)

// checkPresence verifies that every required field (non-pointer, no
// presence:"optional" tag) arrived in the payload and is not null. It
// recurses into nested structs; types with custom JSON or text marshaling
// count as leaves.
func checkPresence(v reflect.Value, raw map[string]json.RawMessage, prefix string) error {
	t := v.Type()
	for i := range t.NumField() {
		field := t.Field(i)
		if !field.IsExported() || field.Anonymous {
			continue
		}
		name := jsonName(field)
		if name == "" {
			continue
		}
		fv := v.Field(i)
		optional := fv.Kind() == reflect.Pointer || field.Tag.Get("presence") == "optional"
		value, present := lookupField(raw, name)
		full := prefix + name
		switch {
		case !present:
			if !optional {
				return fmt.Errorf("field %q is required", full)
			}
		case isNull(value):
			if !optional {
				return fmt.Errorf("field %q must not be null", full)
			}
		case fv.Kind() == reflect.Struct && !isCustomJSON(fv.Type()):
			var nested map[string]json.RawMessage
			if err := json.Unmarshal(value, &nested); err == nil {
				if err := checkPresence(fv, nested, full+"."); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// jsonName mirrors encoding/json field naming: the json tag, or the Go
// field name without a tag.
func jsonName(field reflect.StructField) string {
	tag := field.Tag.Get("json")
	if tag == "-" {
		return ""
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		return field.Name
	}
	return name
}

// lookupField finds a payload key the way encoding/json matches fields:
// exact name first, then case-insensitively.
func lookupField(raw map[string]json.RawMessage, name string) (json.RawMessage, bool) {
	if value, ok := raw[name]; ok {
		return value, true
	}
	for key, value := range raw {
		if strings.EqualFold(key, name) {
			return value, true
		}
	}
	return nil, false
}

func isNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func isCustomJSON(t reflect.Type) bool {
	return t.Implements(marshalerType) ||
		t.Implements(textMarshalerType) ||
		reflect.PointerTo(t).Implements(marshalerType) ||
		reflect.PointerTo(t).Implements(textMarshalerType)
}

// Route binds one method and path to its handler.
type Route struct {
	Method  string
	Pattern string
	Handler http.HandlerFunc
}

// Router serves an exact-match route table. An unknown path answers 404
// with an empty body; a known path with an unsupported method answers 405
// with an empty body and an Allow header listing the sorted allowed methods.
type Router struct {
	routes map[string]map[string]http.HandlerFunc
}

// NewRouter indexes routes by path and method.
func NewRouter(routes ...Route) *Router {
	rt := &Router{routes: make(map[string]map[string]http.HandlerFunc)}
	for _, route := range routes {
		methods, ok := rt.routes[route.Pattern]
		if !ok {
			methods = make(map[string]http.HandlerFunc)
			rt.routes[route.Pattern] = methods
		}
		methods[route.Method] = route.Handler
	}
	return rt
}

func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	methods, ok := rt.routes[r.URL.Path]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	handler, ok := methods[r.Method]
	if !ok {
		allow := make([]string, 0, len(methods))
		for method := range methods {
			allow = append(allow, method)
		}
		sort.Strings(allow)
		w.Header().Set("Allow", strings.Join(allow, ", "))
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	handler(w, r)
}
