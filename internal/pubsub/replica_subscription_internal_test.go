package pubsub

import (
	"context"
	"net"
	"sync"
	"testing"

	gcppubsub "cloud.google.com/go/pubsub/v2"
	"cloud.google.com/go/pubsub/v2/apiv1/pubsubpb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

const testProjectID = "test-project"

// firstCreateFault is what the fake server does on the first CreateSubscription call.
type firstCreateFault int

const (
	faultStallBeforeCreate firstCreateFault = iota
	faultStallAfterCreate
	faultPermissionDenied
)

type faultySubscriberServer struct {
	pubsubpb.UnimplementedSubscriberServer
	fault firstCreateFault

	mu            sync.Mutex
	createCalls   int
	subscriptions map[string]bool
}

func (s *faultySubscriberServer) CreateSubscription(_ context.Context, subscription *pubsubpb.Subscription) (*pubsubpb.Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.createCalls++
	firstCall := s.createCalls == 1
	switch {
	case firstCall && s.fault == faultStallBeforeCreate:
		return nil, status.Error(codes.DeadlineExceeded, "context deadline exceeded")
	case firstCall && s.fault == faultPermissionDenied:
		return nil, status.Error(codes.PermissionDenied, "caller lacks pubsub.subscriptions.create")
	case s.subscriptions[subscription.GetName()]:
		return nil, status.Error(codes.AlreadyExists, "subscription already exists")
	}
	s.subscriptions[subscription.GetName()] = true
	if firstCall && s.fault == faultStallAfterCreate {
		return nil, status.Error(codes.DeadlineExceeded, "response lost after the subscription was created")
	}
	return subscription, nil
}

func (s *faultySubscriberServer) DeleteSubscription(_ context.Context, request *pubsubpb.DeleteSubscriptionRequest) (*emptypb.Empty, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.subscriptions, request.GetSubscription())
	return &emptypb.Empty{}, nil
}

func (s *faultySubscriberServer) state() (createCalls int, subscriptions []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name := range s.subscriptions {
		subscriptions = append(subscriptions, name)
	}
	return s.createCalls, subscriptions
}

func newFaultyPubsubClient(t *testing.T, fault firstCreateFault) (*gcppubsub.Client, *faultySubscriberServer) {
	t.Helper()
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	subscriber := &faultySubscriberServer{fault: fault, subscriptions: map[string]bool{}}
	server := grpc.NewServer()
	pubsubpb.RegisterSubscriberServer(server, subscriber)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	client, err := gcppubsub.NewClient(context.Background(), testProjectID,
		option.WithEndpoint(listener.Addr().String()),
		option.WithoutAuthentication(),
		option.WithGRPCDialOption(grpc.WithTransportCredentials(insecure.NewCredentials())),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return client, subscriber
}

func TestCreateReplicaSubscription_RetriesAfterStalledFirstAttempt(t *testing.T) {
	client, subscriber := newFaultyPubsubClient(t, faultStallBeforeCreate)

	subscriptionName, cleanup, err := CreateReplicaSubscription(context.Background(), client, testProjectID, "router-invalidation", "router-invalidation-replica")

	require.NoError(t, err)
	createCalls, subscriptions := subscriber.state()
	assert.Equal(t, 2, createCalls)
	assert.Equal(t, []string{subscriptionName}, subscriptions)
	cleanup()
	_, subscriptions = subscriber.state()
	assert.Empty(t, subscriptions)
}

func TestCreateReplicaSubscription_TreatsAlreadyExistsOnRetryAsCreated(t *testing.T) {
	client, subscriber := newFaultyPubsubClient(t, faultStallAfterCreate)

	subscriptionName, cleanup, err := CreateReplicaSubscription(context.Background(), client, testProjectID, "router-invalidation", "router-invalidation-replica")

	require.NoError(t, err)
	t.Cleanup(cleanup)
	createCalls, subscriptions := subscriber.state()
	assert.Equal(t, 2, createCalls)
	assert.Equal(t, []string{subscriptionName}, subscriptions)
}

func TestCreateReplicaSubscription_DoesNotRetryPermanentFailure(t *testing.T) {
	client, subscriber := newFaultyPubsubClient(t, faultPermissionDenied)

	_, _, err := CreateReplicaSubscription(context.Background(), client, testProjectID, "router-invalidation", "router-invalidation-replica")

	require.Error(t, err)
	assert.Equal(t, codes.PermissionDenied, status.Code(err))
	createCalls, _ := subscriber.state()
	assert.Equal(t, 1, createCalls)
}
