package svc

import "net"

// Tests open listeners on purpose (httptest, bufconn alternatives).
func listenInTest() { _, _ = net.Listen("tcp", "127.0.0.1:0") }
