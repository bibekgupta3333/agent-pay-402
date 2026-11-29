package x402

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
)

// ErrAmbiguousKey is returned for a JSON object with a repeated key, or with a key that differs
// from a declared field only by case. encoding/json matches keys case-insensitively and lets the
// last one win, so {"value":"1","VALUE":"10000"} would decode as 10000 here while another parser
// reads 1: a parser differential on the money path. We refuse such documents outright.
var ErrAmbiguousKey = errors.New("x402: ambiguous JSON key")

// ErrTrailingData is returned (with ErrMalformed) for a document with anything but whitespace after
// the top-level value.
var ErrTrailingData = errors.New("x402: data after the top-level value")

var rawMessageType = reflect.TypeFor[json.RawMessage]()

// checkKeys walks the JSON document raw, typed as t, and rejects ambiguous keys at any depth.
// Repeated keys are rejected everywhere; case variants only where t declares the fields
// (extension payloads are opaque to us).
func checkKeys(raw []byte, t reflect.Type) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // D-08: no floats, even while skipping numbers
	if err := walkValue(dec, t); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("%w: %w", ErrMalformed, ErrTrailingData)
	}
	return nil
}

// walkValue consumes one JSON value from dec. t is the Go type it decodes into, or nil if opaque.
func walkValue(dec *json.Decoder, t reflect.Type) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%w: json: %w", ErrMalformed, err)
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil // scalar
	}
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch d {
	case '{':
		return walkObject(dec, t)
	case '[':
		var elem reflect.Type
		if t != nil && t.Kind() == reflect.Slice && t != rawMessageType {
			elem = t.Elem()
		}
		for dec.More() {
			if err := walkValue(dec, elem); err != nil {
				return err
			}
		}
		_, err := dec.Token() // ']'
		return err
	}
	return fmt.Errorf("%w: unexpected %v", ErrMalformed, d)
}

// walkObject consumes the members of an object whose '{' has been read.
func walkObject(dec *json.Decoder, t reflect.Type) error {
	var declared map[string]reflect.Type
	if t != nil && t.Kind() == reflect.Struct {
		declared = jsonFields(t)
	}
	seen := make(map[string]bool)
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("%w: json: %w", ErrMalformed, err)
		}
		k, _ := tok.(string) // the decoder guarantees object keys are strings
		if seen[k] {
			return fmt.Errorf("%w: %w: repeated key %.32q", ErrMalformed, ErrAmbiguousKey, k)
		}
		seen[k] = true
		child, exact := declared[k]
		if declared != nil && !exact && declaredFold(declared, k) {
			return fmt.Errorf("%w: %w: key %.32q differs from a field only by case", ErrMalformed, ErrAmbiguousKey, k)
		}
		if err := walkValue(dec, child); err != nil {
			return err
		}
	}
	_, err := dec.Token() // '}'
	return err
}
