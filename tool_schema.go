package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"reflect"
	"strings"
	"unicode/utf8"
)

// A deliberately small, fail-closed JSON Schema subset. Unsupported constraints
// are rejected at discovery; callers cannot silently bypass them.
type toolSchema struct {
	Type                 string                 `json:"type"`
	Title                string                 `json:"title,omitempty"`
	Description          string                 `json:"description,omitempty"`
	Properties           map[string]*toolSchema `json:"properties,omitempty"`
	Required             []string               `json:"required,omitempty"`
	AdditionalProperties *bool                  `json:"additionalProperties,omitempty"`
	Items                *toolSchema            `json:"items,omitempty"`
	Enum                 []any                  `json:"enum,omitempty"`
	MinLength            *int                   `json:"minLength,omitempty"`
	MaxLength            *int                   `json:"maxLength,omitempty"`
	MinItems             *int                   `json:"minItems,omitempty"`
	MaxItems             *int                   `json:"maxItems,omitempty"`
	Minimum              *float64               `json:"minimum,omitempty"`
	Maximum              *float64               `json:"maximum,omitempty"`
}

func decodeStrict(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("Invalid JSON")
	}
	return nil
}
func checkSchema(s *toolSchema, depth int) error {
	if s == nil || depth > 5 {
		return errors.New("Unsupported schema depth")
	}
	if len(s.Title) > 256 || len(s.Description) > 2000 || len(s.Enum) > 50 {
		return errors.New("Schema metadata limit")
	}
	switch s.Type {
	case "object":
		if len(s.Properties) > 40 || len(s.Required) > 40 || (s.AdditionalProperties != nil && *s.AdditionalProperties) {
			return errors.New("Open or oversized object schema")
		}
		seen := map[string]bool{}
		for _, name := range s.Required {
			if seen[name] || s.Properties[name] == nil {
				return errors.New("Invalid required property")
			}
			seen[name] = true
		}
		for k, v := range s.Properties {
			if !validText(k, 1, 128) {
				return errors.New("Invalid property name")
			}
			if err := checkSchema(v, depth+1); err != nil {
				return err
			}
		}
	case "array":
		if err := checkSchema(s.Items, depth+1); err != nil {
			return err
		}
	case "string", "number", "integer", "boolean", "null":
	default:
		return errors.New("Unsupported schema type")
	}
	if s.Type != "object" && (s.Properties != nil || s.Required != nil || s.AdditionalProperties != nil) {
		return errors.New("Object constraints on non-object")
	}
	if s.Type != "array" && (s.Items != nil || s.MinItems != nil || s.MaxItems != nil) {
		return errors.New("Array constraints on non-array")
	}
	if s.Type != "string" && (s.MinLength != nil || s.MaxLength != nil) {
		return errors.New("String constraints on non-string")
	}
	if s.Type != "number" && s.Type != "integer" && (s.Minimum != nil || s.Maximum != nil) {
		return errors.New("Numeric constraints on non-number")
	}
	for _, p := range []*int{s.MinLength, s.MaxLength, s.MinItems, s.MaxItems} {
		if p != nil && (*p < 0 || *p > 16000) {
			return errors.New("Schema bound exceeds limit")
		}
	}
	if s.MinLength != nil && s.MaxLength != nil && *s.MinLength > *s.MaxLength {
		return errors.New("Invalid length bounds")
	}
	if s.MinItems != nil && s.MaxItems != nil && *s.MinItems > *s.MaxItems {
		return errors.New("Invalid item bounds")
	}
	if s.Minimum != nil && s.Maximum != nil && *s.Minimum > *s.Maximum {
		return errors.New("Invalid numeric bounds")
	}
	return nil
}
func parseToolSchema(raw []byte) (*toolSchema, string, error) {
	if len(raw) == 0 || len(raw) > 16384 {
		return nil, "", errors.New("Schema size limit")
	}
	var s toolSchema
	if err := decodeStrict(raw, &s); err != nil {
		return nil, "", err
	}
	if s.Type != "object" {
		return nil, "", errors.New("Tool arguments must be object")
	}
	if err := checkSchema(&s, 0); err != nil {
		return nil, "", err
	}
	canonical, err := json.Marshal(s)
	if err != nil {
		return nil, "", err
	}
	return &s, digest(string(canonical)), nil
}
func validateValue(s *toolSchema, v any) error {
	if len(s.Enum) > 0 {
		match := false
		for _, x := range s.Enum {
			if reflect.DeepEqual(x, v) {
				match = true
				break
			}
		}
		if !match {
			return errors.New("Value not in enum")
		}
	}
	switch s.Type {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return errors.New("Expected object")
		}
		for _, name := range s.Required {
			if _, ok = m[name]; !ok {
				return errors.New("Missing required property")
			}
		}
		for k, x := range m {
			child, ok := s.Properties[k]
			if !ok {
				return errors.New("Unexpected property")
			}
			if err := validateValue(child, x); err != nil {
				return err
			}
		}
	case "array":
		a, ok := v.([]any)
		if !ok || len(a) > 100 {
			return errors.New("Invalid array")
		}
		if s.MinItems != nil && len(a) < *s.MinItems || s.MaxItems != nil && len(a) > *s.MaxItems {
			return errors.New("Array length out of range")
		}
		for _, x := range a {
			if err := validateValue(s.Items, x); err != nil {
				return err
			}
		}
	case "string":
		x, ok := v.(string)
		if !ok || !utf8.ValidString(x) || strings.ContainsRune(x, 0) {
			return errors.New("Invalid string")
		}
		n := utf8.RuneCountInString(x)
		if s.MinLength != nil && n < *s.MinLength || s.MaxLength != nil && n > *s.MaxLength {
			return errors.New("String length out of range")
		}
	case "number", "integer":
		x, ok := v.(json.Number)
		if !ok {
			return errors.New("Expected number")
		}
		n, err := x.Float64()
		if err != nil || math.IsInf(n, 0) || math.IsNaN(n) || s.Type == "integer" && (math.Trunc(n) != n || math.Abs(n) > 9007199254740991) || s.Minimum != nil && n < *s.Minimum || s.Maximum != nil && n > *s.Maximum {
			return errors.New("Numeric constraint failed")
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return errors.New("Expected boolean")
		}
	case "null":
		if v != nil {
			return errors.New("Expected null")
		}
	default:
		return errors.New("Unknown schema")
	}
	return nil
}
func validateToolArgs(s *toolSchema, raw []byte) error {
	if len(raw) == 0 || len(raw) > 16384 {
		return errors.New("Argument size limit")
	}
	var v any
	if err := decodeStrict(raw, &v); err != nil {
		return err
	}
	return validateValue(s, v)
}
