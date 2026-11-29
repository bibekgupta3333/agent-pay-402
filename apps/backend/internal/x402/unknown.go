package x402

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// UnmarshalJSON decodes the declared fields and keeps every other key in Unknown.
func (r *PaymentRequirements) UnmarshalJSON(b []byte) error {
	type plain PaymentRequirements // no methods: avoids recursion
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	u, err := unknownKeys(b, reflect.TypeFor[PaymentRequirements]())
	if err != nil {
		return err
	}
	p.Unknown = u
	*r = PaymentRequirements(p)
	return nil
}

// MarshalJSON writes the declared fields plus Unknown.
func (r PaymentRequirements) MarshalJSON() ([]byte, error) {
	type plain PaymentRequirements
	b, err := json.Marshal(plain(r))
	if err != nil {
		return nil, err
	}
	return withUnknown(b, r.Unknown, reflect.TypeFor[PaymentRequirements]())
}

// UnmarshalJSON decodes the declared fields and keeps every other key in Unknown.
func (e *Extra) UnmarshalJSON(b []byte) error {
	type plain Extra
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	u, err := unknownKeys(b, reflect.TypeFor[Extra]())
	if err != nil {
		return err
	}
	p.Unknown = u
	*e = Extra(p)
	return nil
}

// MarshalJSON writes the declared fields plus Unknown.
func (e Extra) MarshalJSON() ([]byte, error) {
	type plain Extra
	b, err := json.Marshal(plain(e))
	if err != nil {
		return nil, err
	}
	return withUnknown(b, e.Unknown, reflect.TypeFor[Extra]())
}

// unknownKeys returns the keys of the JSON object b that match no json tag of struct t (compared
// case-insensitively, as encoding/json does), with compacted values; nil if there are none.
func unknownKeys(b []byte, t reflect.Type) (map[string]json.RawMessage, error) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, err
	}
	declared := jsonFields(t)
	var out map[string]json.RawMessage
	for k, v := range all {
		if declaredFold(declared, k) {
			continue
		}
		var c bytes.Buffer
		if err := json.Compact(&c, v); err != nil {
			return nil, err
		}
		if out == nil {
			out = make(map[string]json.RawMessage)
		}
		out[k] = c.Bytes()
	}
	return out, nil
}

// withUnknown merges unknown keys into the JSON object b of struct type t. An unknown key may not
// name a declared field of t. Map marshalling sorts the keys.
func withUnknown(b []byte, unknown map[string]json.RawMessage, t reflect.Type) ([]byte, error) {
	if len(unknown) == 0 {
		return b, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	declared := jsonFields(t)
	for k, v := range unknown {
		if declaredFold(declared, k) {
			return nil, fmt.Errorf("x402: unknown key %q shadows a declared field", k)
		}
		m[k] = v
	}
	return json.Marshal(m)
}

// jsonFields maps each json tag name of struct t to its field type. Fields tagged "-" are skipped.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	out := make(map[string]reflect.Type, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		out[name] = f.Type
	}
	return out
}

// declaredFold reports whether k equals a declared name, ignoring case.
func declaredFold(declared map[string]reflect.Type, k string) bool {
	for name := range declared {
		if strings.EqualFold(name, k) {
			return true
		}
	}
	return false
}
