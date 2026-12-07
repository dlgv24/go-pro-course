package main

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"

	"encoding/json"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

func StartMyMicroservice(ctx context.Context, address string, acl string) error {
	aclData, err := ParseACL(acl)
	if err != nil {
		return err
	}

	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}

	broker := NewEventBroker()

	server := grpc.NewServer(
		grpc.UnaryInterceptor(NewUnaryAccessInterceptor(aclData, broker.Publish)),
		grpc.StreamInterceptor(NewStreamAccessInterceptor(aclData, broker.Publish)),
	)

	RegisterBizServer(server, MyBizServer{})
	RegisterAdminServer(server, MyAdminServer{broker: broker})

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

func NewUnaryAccessInterceptor(acl ACLInfo, publish func(*Event)) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		consumer, err := GetConsumer(ctx)
		if err != nil {
			return nil, err
		}
		if ok := acl.CheckAccess(consumer, info.FullMethod); !ok {
			return nil, status.Error(codes.Unauthenticated, "access denied")
		}

		event, err := NewEvent(ctx, info.FullMethod)
		if err != nil {
			return nil, err
		}
		publish(event)

		return handler(ctx, req)
	}
}

func NewStreamAccessInterceptor(acl ACLInfo, publish func(*Event)) grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		consumer, err := GetConsumer(ss.Context())
		if err != nil {
			return err
		}
		if ok := acl.CheckAccess(consumer, info.FullMethod); !ok {
			return status.Error(codes.Unauthenticated, "access denied")
		}

		event, err := NewEvent(ss.Context(), info.FullMethod)
		if err != nil {
			return err
		}
		publish(event)

		return handler(srv, ss)
	}
}

type MyAdminServer struct {
	UnimplementedAdminServer
	broker *EventBroker
}

func NewEvent(ctx context.Context, fullMethod string) (*Event, error) {
	consumer, err := GetConsumer(ctx)
	if err != nil {
		return nil, err
	}
	p, ok := peer.FromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "no peer metadata")
	}
	return &Event{
		Timestamp: time.Now().Unix(),
		Consumer:  consumer,
		Method:    fullMethod,
		Host:      p.Addr.String(),
	}, nil
}

type EventBroker struct {
	subs map[chan *Event]context.Context
	mu   *sync.RWMutex
}

func NewEventBroker() *EventBroker {
	return &EventBroker{
		subs: make(map[chan *Event]context.Context),
		mu:   &sync.RWMutex{},
	}
}

func (e *EventBroker) Subscribe(ctx context.Context) chan *Event {
	ch := make(chan *Event, 100)
	e.mu.Lock()
	e.subs[ch] = ctx
	e.mu.Unlock()
	return ch
}

func (e *EventBroker) Unsubscribe(ch chan *Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.subs[ch]
	if !ok {
		return
	}
	delete(e.subs, ch)
	close(ch)
}

func (e *EventBroker) Publish(event *Event) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for ch, ctx := range e.subs {
		select {
		case ch <- event:
		case <-ctx.Done():
		}
	}
}

func (s MyAdminServer) Logging(req *Nothing, stream Admin_LoggingServer) error {
	ctx := stream.Context()
	childCtx, cancel := context.WithCancel(ctx)
	ch := s.broker.Subscribe(childCtx)
	defer func() {
		cancel()
		s.broker.Unsubscribe(ch)
	}()
	for {
		select {
		case <-childCtx.Done():
			return childCtx.Err()
		case event, ok := <-ch:
			if !ok {
				return nil
			}
			if err := stream.Send(event); err != nil {
				return err
			}
		}
	}
}

func (s MyAdminServer) Statistics(req *StatInterval, stream Admin_StatisticsServer) error {
	ctx := stream.Context()
	childCtx, cancel := context.WithCancel(ctx)
	ch := s.broker.Subscribe(childCtx)
	defer func() {
		cancel()
		s.broker.Unsubscribe(ch)
	}()

	byMethod := make(map[string]uint64)
	byConsumer := make(map[string]uint64)

	ticker := time.NewTicker(time.Duration(req.IntervalSeconds) * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-childCtx.Done():
			return childCtx.Err()
		case event, ok := <-ch:
			if !ok {
				return nil
			}
			byMethod[event.Method]++
			byConsumer[event.Consumer]++

		case <-ticker.C:
			stat := &Stat{
				Timestamp:  time.Now().Unix(),
				ByMethod:   byMethod,
				ByConsumer: byConsumer,
			}
			if err := stream.Send(stat); err != nil {
				return err
			}
			byMethod = make(map[string]uint64)
			byConsumer = make(map[string]uint64)
		}
	}
}

// тут вы пишете код
// обращаю ваше внимание - в этом задании запрещены глобальные переменные
