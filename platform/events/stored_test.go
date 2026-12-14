package events

import (
	"encoding/json"
	"strings"
	"testing"
)

// An outbox row keeps how to send the event; the envelope on the wire does
// not gain those fields.
func TestStoredKeepsFormatAndDestination(t *testing.T) {
	e := Event{ID: "e-1", Type: "org.member.added", Version: 1, Payload: json.RawMessage(`{"a":1}`),
		Format: Raw, Destination: "authz"}

	row, err := json.Marshal(stored{Event: e, Format: e.Format, Destination: e.Destination})
	if err != nil {
		t.Fatal(err)
	}
	var st stored
	if err := json.Unmarshal(row, &st); err != nil {
		t.Fatal(err)
	}
	if st.Format != Raw || st.Destination != "authz" || st.ID != "e-1" || string(st.Payload) != `{"a":1}` {
		t.Errorf("row decoded to %+v", st)
	}

	wire, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wire), "format") || strings.Contains(string(wire), "destination") {
		t.Errorf("envelope gained transport fields: %s", wire)
	}
}

// A row written before Format existed is an envelope to the default
// destination, which is what it was.
func TestOldOutboxRowIsAnEnvelope(t *testing.T) {
	var st stored
	if err := json.Unmarshal([]byte(`{"id":"e","type":"t","version":1,"payload":{}}`), &st); err != nil {
		t.Fatal(err)
	}
	if st.Format != Envelope || st.Destination != "" {
		t.Errorf("old row = %+v", st)
	}
}
