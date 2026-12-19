package amqp

import (
	"os"
	"testing"
)

func testRabbitMQURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("DX_TEST_RABBITMQ_URL")
	if u == "" {
		t.Skip("set DX_TEST_RABBITMQ_URL to run live RabbitMQ integration tests")
	}
	return u
}
