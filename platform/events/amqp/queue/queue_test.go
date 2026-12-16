package queue

import (
	"reflect"
	"testing"
	"time"

	amqp091 "github.com/rabbitmq/amqp091-go"
)

// The handler sees every field a consumer reads, with header values of the
// types the broker decoded (an int64 stays an int64).
func TestFromDriverCopiesWhatAHandlerReads(t *testing.T) {
	at := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	got := fromDriver(amqp091.Delivery{
		Body: []byte(`{"a":1}`), MessageId: "m-1", Type: "t", Exchange: "ex", RoutingKey: "rk",
		Headers:     amqp091.Table{"x-dx-attempt": int64(3), "x-dx-delivered": "a@b.in"},
		Redelivered: true, Timestamp: at,
	})
	want := Delivery{
		Body: []byte(`{"a":1}`), MessageID: "m-1", Type: "t", Exchange: "ex", RoutingKey: "rk",
		Headers:     map[string]any{"x-dx-attempt": int64(3), "x-dx-delivered": "a@b.in"},
		Redelivered: true, Timestamp: at,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if fromDriver(amqp091.Delivery{}).Headers != nil {
		t.Error("no headers must stay nil")
	}
}

func TestQueueArguments(t *testing.T) {
	if q := Queue("q"); q.args != nil {
		t.Errorf("plain queue has arguments %v", q.args)
	}
	q := Queue("q", DeadLetterTo("q.dlx"))
	if !reflect.DeepEqual(q.args, amqp091.Table{"x-dead-letter-exchange": "q.dlx"}) {
		t.Errorf("args = %v", q.args)
	}
}

func TestNilTopologyDeclaresNothing(t *testing.T) {
	var top Topology
	if err := top.declare(nil); err != nil { // a nil channel would panic if used
		t.Fatal(err)
	}
}
