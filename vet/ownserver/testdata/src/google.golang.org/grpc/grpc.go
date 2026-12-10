// Package grpc is a stand-in for google.golang.org/grpc: the analyzer matches
// on the full name (*google.golang.org/grpc.Server).Serve, so the stand-in
// only needs that path and that method.
package grpc

import "net"

type Server struct{}

func NewServer() *Server { return &Server{} }

func (s *Server) Serve(lis net.Listener) error { return nil }

func (s *Server) GracefulStop() {}
