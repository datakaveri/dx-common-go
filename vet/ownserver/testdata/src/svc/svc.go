package svc

import (
	"net"
	"net/http"

	"google.golang.org/grpc"
)

func reported(h http.Handler) {
	_ = http.ListenAndServe(":8080", h)              // want `own server \(http.ListenAndServe\): return the handler from bootstrap.Spec.Wire`
	_ = http.ListenAndServeTLS(":8443", "c", "k", h) // want `own server \(http.ListenAndServeTLS\)`
	srv := &http.Server{Addr: ":8080", Handler: h}
	_ = srv.ListenAndServe()               // want `own server \(http.Server.ListenAndServe\)`
	lis, _ := net.Listen("tcp", ":9090")   // want `own server \(net.Listen\): bootstrap.Run opens the listeners`
	_ = srv.Serve(lis)                     // want `own server \(http.Server.Serve\)`
	_ = grpc.NewServer().Serve(lis)        // want `own server \(grpc.Server.Serve\): return the server from bootstrap.Spec.GRPC`
	go func() { _ = http.Serve(lis, h) }() // want `own server \(http.Serve\)`
}

// A method value is not a call: only calls are reported.
func notReported(h http.Handler) {
	srv := &http.Server{Handler: h}
	_ = srv.Shutdown
	_ = http.NewServeMux()
	grpc.NewServer().GracefulStop()
}

// A local type with the same method names is not net/http.
type fake struct{}

func (fake) ListenAndServe() error { return nil }

func localType() { _ = fake{}.ListenAndServe() }

func allowed(h http.Handler) {
	// The SADx adaptor serves its own mux until it moves onto bootstrap.
	//dxvet:allow ownserver SADx adaptor not on bootstrap yet (Phase 5)
	_ = http.ListenAndServe(":8080", h)
}
