package main

import (
	"context"
	"net"
	"strings"

	"encoding/json"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func StartMyMicroservice(ctx context.Context, address string, acl string) error {
	aclData, err := ParseACL(acl)
	if err != nil {
		return err
	}

	_ = aclData

	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}

	server := grpc.NewServer()

	RegisterBizServer(server, MyBizServer{})

	childCtx, cancel := context.WithCancel(ctx)

	go func() {
		err = server.Serve(listener)
		cancel()
	}()

	go func() {
		<-childCtx.Done()
		server.Stop()
	}()

	return nil

}

type ACLInfo map[string][]string

func ParseACL(acl string) (ACLInfo, error) {
	var result map[string][]string
	err := json.Unmarshal([]byte(acl), &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func CheckMethod(method, methodPattern string) bool {
	m := strings.Split(method, "/")
	pattern := strings.Split(methodPattern, "/")
	if len(m) != len(pattern) || len(m) != 3 || m[0] != "" {
		return false
	}

	for i := 0; i < 2; i++ {
		if m[i] != pattern[i] {
			return false
		}
	}

	if pattern[2] == "*" || pattern[2] == "" || pattern[2] == m[2] {
		return true
	}

	return false
}

func (a *ACLInfo) CheckAccess(consumer string, method string) bool {
	methodPatterns, ok := (*a)[consumer]
	if !ok {
		return false
	}

	for _, pattern := range methodPatterns {
		if CheckMethod(method, pattern) {
			return true
		}
	}

	return false
}

type MyBizServer struct {
	UnimplementedBizServer
}

func (MyBizServer) Check(ctx context.Context, stub *Nothing) (*Nothing, error) {
	return &Nothing{}, nil
}
func (MyBizServer) Add(ctx context.Context, stub *Nothing) (*Nothing, error) {
	return &Nothing{}, nil
}
func (MyBizServer) Test(ctx context.Context, stub *Nothing) (*Nothing, error) {
	return &Nothing{}, nil
}

var _ BizServer = MyBizServer{} // Проверка соответствия интерфейсу BizServer

func GetConsumer(ctx context.Context) (string, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return "", status.Error(codes.Unauthenticated, "no consumer metadata")
	}

	consumers := md.Get("consumer")
	if len(consumers) == 0 {
		return "", status.Error(codes.Unauthenticated, "no consumer metadata")
	}

	if len(consumers) > 1 {
		return "", status.Error(codes.Unauthenticated, "multiple consumer metadata")
	}

	if consumers[0] == "" {
		return "", status.Error(codes.Unauthenticated, "no consumer metadata")
	}

	return consumers[0], nil
}

func NewAccessInterceptor(acl ACLInfo) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {

	}
}

// тут вы пишете код
// обращаю ваше внимание - в этом задании запрещены глобальные переменные
