package auditing

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// UnmarshalJSON decodes a Record and reads amount as either a JSON number
// (the Java controlplane: BigDecimal) or a decimal string (Go publishers).
// Without this, one numeric amount fails the whole event and the consumer
// dead-letters it. The number's text is kept as is (no float rounding).
// Marshalling is unchanged: amount stays a string.
func (r *Record) UnmarshalJSON(b []byte) error {
	type plain Record // same fields, no methods: no recursion
	aux := struct {
		*plain
		Amount json.RawMessage `json:"amount,omitempty"` // shadows plain.Amount
	}{plain: (*plain)(r)}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	amount, err := decodeAmount(aux.Amount)
	if err != nil {
		return err
	}
	r.Amount = amount
	return nil
}

// decodeAmount returns the decimal text of a number or string; "" for absent
// or null.
func decodeAmount(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", err
		}
		return s, nil
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return "", fmt.Errorf("auditing: amount must be a number or a string: %w", err)
	}
	return n.String(), nil
}
