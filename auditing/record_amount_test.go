package auditing

import (
	"encoding/json"
	"testing"
)

// The Java controlplane publishes amount as a JSON number (BigDecimal, e.g.
// credit request events); Go publishers send a decimal string. A consumer
// must read both, or every Java credit event fails to decode as a whole.
func TestRecordUnmarshalAmount(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"java number", `{"id":"e1","amount":250.5}`, "250.5"},
		{"java integer", `{"id":"e1","amount":100}`, "100"},
		{"java big decimal", `{"id":"e1","amount":12345678901234567890.123}`, "12345678901234567890.123"},
		{"go string", `{"id":"e1","amount":"42.00"}`, "42.00"},
		{"absent", `{"id":"e1"}`, ""},
		{"null", `{"id":"e1","amount":null}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r Record
			if err := json.Unmarshal([]byte(tc.body), &r); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if r.Amount != tc.want || r.ID != "e1" {
				t.Fatalf("Amount = %q, ID = %q; want %q, e1", r.Amount, r.ID, tc.want)
			}
		})
	}
}

// Anything but a number, string or null is still a malformed event.
func TestRecordUnmarshalAmountRejectsOtherTypes(t *testing.T) {
	for _, body := range []string{`{"amount":true}`, `{"amount":{"v":1}}`, `{"amount":[1]}`} {
		var r Record
		if err := json.Unmarshal([]byte(body), &r); err == nil {
			t.Errorf("%s: expected an error, got Amount %q", body, r.Amount)
		}
	}
}

// Decoding must keep every other field; the custom decoder only changes amount.
func TestRecordUnmarshalKeepsOtherFields(t *testing.T) {
	body := `{"id":"e1","user_id":"u1","action":"CREDIT_REQUEST","size_bytes":7,"asset_id":"a1","amount":5}`
	var r Record
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	if r.ID != "e1" || r.UserID != "u1" || r.Action != "CREDIT_REQUEST" || r.SizeBytes != 7 || r.AssetID != "a1" || r.Amount != "5" {
		t.Fatalf("record = %+v", r)
	}
}

// Marshalling is unchanged: Go publishers keep sending amount as a string.
func TestRecordMarshalAmountUnchanged(t *testing.T) {
	b, err := json.Marshal(Record{ID: "e1", Amount: "42.00"})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["amount"] != "42.00" {
		t.Fatalf("amount = %#v", m["amount"])
	}
}
