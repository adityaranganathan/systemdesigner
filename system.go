package main

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/lithammer/shortuuid/v3"
)

const (
	ClientType       = "client"
	ServerType       = "server"
	LoadBalancerType = "load balancer"
	maxNodes         = 24
	maxEdges         = 32
	maxRunTime       = 45 * time.Second
)

type Node interface {
	GetID() string
	GetType() string
	GetMetrics() []Metric
	GetPosition() Position
	SetPosition(Position)
	Run(context.Context, *sync.WaitGroup, func())
	Reset()
}

type Edge struct {
	ID       string
	SourceID string
	TargetID string
}

type Sender interface {
	SetOutChannels(chan Request, chan Response)
}

type Receiver interface {
	SetInChannels(chan Request, chan Response)
}

type Request struct {
	SentAt time.Time
}

type Response struct {
	SentAt time.Time
}

type Position struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type System struct {
	ID        string
	mu        sync.Mutex
	nodeStore map[string]Node
	edgeStore map[string]Edge
	lastUsed  time.Time
	sockets   int
	cancelRun context.CancelFunc
	runDone   chan struct{}

	metricsMu sync.Mutex
	metrics   map[string]metricUpdate
	revision  uint64
}

func NewSystem() *System {
	return &System{
		ID:        shortuuid.New(),
		nodeStore: map[string]Node{},
		edgeStore: map[string]Edge{},
		lastUsed:  time.Now(),
		metrics:   map[string]metricUpdate{},
	}
}

func (s *System) AddNode(nodeType string) (Node, error) {
	if len(s.nodeStore) >= maxNodes {
		return nil, errors.New("this system has reached its node limit")
	}
	var node Node
	switch nodeType {
	case ClientType:
		node = NewClient(s.publish)
	case ServerType:
		node = NewServer(s.publish)
	case LoadBalancerType:
		node = NewLoadBalancer(s.publish)
	default:
		return nil, errors.New("unknown node type")
	}
	node.SetPosition(Position{X: 500, Y: 150})
	s.nodeStore[node.GetID()] = node
	return node, nil
}

func (s *System) DeleteNode(id string) {
	delete(s.nodeStore, id)
	for edgeID, edge := range s.edgeStore {
		if edge.SourceID == id || edge.TargetID == id {
			delete(s.edgeStore, edgeID)
		}
	}
}

func (s *System) AddEdge(sourceID, targetID string) (Edge, error) {
	if len(s.edgeStore) >= maxEdges {
		return Edge{}, errors.New("this system has reached its connection limit")
	}
	if _, ok := s.nodeStore[sourceID].(Sender); !ok {
		return Edge{}, errors.New("connect from a client or load balancer")
	}
	if _, ok := s.nodeStore[targetID].(Receiver); !ok {
		return Edge{}, errors.New("connect to a server or load balancer")
	}
	// The simulation has one input per receiver and one output per client.
	upstream := make(map[string]string, len(s.edgeStore))
	for _, edge := range s.edgeStore {
		if edge.TargetID == targetID {
			return Edge{}, errors.New("this node already has an incoming connection")
		}
		if edge.SourceID == sourceID && s.nodeStore[sourceID].GetType() == ClientType {
			return Edge{}, errors.New("this client already has an outgoing connection")
		}
		upstream[edge.TargetID] = edge.SourceID
	}
	for id := sourceID; id != ""; id = upstream[id] {
		if id == targetID {
			return Edge{}, errors.New("connections cannot form a loop")
		}
	}
	edge := Edge{ID: shortuuid.New(), SourceID: sourceID, TargetID: targetID}
	s.edgeStore[edge.ID] = edge
	return edge, nil
}

func (s *System) start(parent context.Context, slots chan struct{}) error {
	s.stop()
	select {
	case slots <- struct{}{}:
	default:
		return errors.New("all simulation slots are busy. Try again shortly")
	}

	ctx, cancel := context.WithTimeout(parent, maxRunTime)
	done := make(chan struct{})
	s.cancelRun = cancel
	s.runDone = done

	s.metricsMu.Lock()
	s.metrics = make(map[string]metricUpdate, len(s.nodeStore))
	s.metricsMu.Unlock()
	for _, node := range s.nodeStore {
		node.Reset()
		s.publish(Message{NodeID: node.GetID(), Metrics: node.GetMetrics()})
	}
	for _, edge := range s.edgeStore {
		requests := make(chan Request, 1000)
		responses := make(chan Response, 1000)
		s.nodeStore[edge.SourceID].(Sender).SetOutChannels(requests, responses)
		s.nodeStore[edge.TargetID].(Receiver).SetInChannels(requests, responses)
	}

	var clients sync.WaitGroup
	var workers sync.WaitGroup
	// Hold references until the run ends so its channels can be released even
	// if the visitor removed a node from the graph during the simulation.
	nodes := make([]Node, 0, len(s.nodeStore))
	for _, node := range s.nodeStore {
		if client, ok := node.(*Client); ok && client.outRequests != nil {
			clients.Add(1)
		}
		nodes = append(nodes, node)
		node.Run(ctx, &workers, clients.Done)
	}
	go func() {
		clients.Wait()
		cancel()
	}()
	go func() {
		workers.Wait()
		for _, node := range nodes {
			node.Reset()
		}
		cancel()
		<-slots
		close(done)
	}()
	return nil
}

func (s *System) stop() {
	if s.cancelRun != nil {
		s.cancelRun()
		<-s.runDone
		s.cancelRun = nil
	}
}

func send[T any](ctx context.Context, ch chan<- T, value T) bool {
	select {
	case <-ctx.Done():
		return false
	case ch <- value:
		return true
	}
}
