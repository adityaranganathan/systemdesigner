package main

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lithammer/shortuuid/v3"
)

type LoadBalancer struct {
	ID       string
	Type     string
	Position Position

	InRequests  chan Request
	InResponses chan Response
	Targets     []Target
	publish     func(Message)
}

type Target struct {
	OutRequests  chan Request
	OutResponses chan Response
}

func NewLoadBalancer(publish func(Message)) *LoadBalancer {
	return &LoadBalancer{ID: shortuuid.New(), Type: LoadBalancerType, publish: publish}
}

func (lb *LoadBalancer) GetID() string          { return lb.ID }
func (lb *LoadBalancer) GetType() string        { return lb.Type }
func (lb *LoadBalancer) GetPosition() Position  { return lb.Position }
func (lb *LoadBalancer) SetPosition(p Position) { lb.Position = p }

func (lb *LoadBalancer) SetInChannels(requests chan Request, responses chan Response) {
	lb.InRequests = requests
	lb.InResponses = responses
}

func (lb *LoadBalancer) SetOutChannels(requests chan Request, responses chan Response) {
	lb.Targets = append(lb.Targets, Target{OutRequests: requests, OutResponses: responses})
}

func (lb *LoadBalancer) Run(ctx context.Context, wg *sync.WaitGroup, _ func()) {
	if lb.InRequests == nil || len(lb.Targets) == 0 {
		return
	}
	var processed int32
	wg.Add(1 + len(lb.Targets))
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(metricsInterval)
		defer ticker.Stop()
		next := 0
		for {
			select {
			case <-ctx.Done():
				return
			case request := <-lb.InRequests:
				if !send(ctx, lb.Targets[next].OutRequests, request) {
					return
				}
				next = (next + 1) % len(lb.Targets)
			case <-ticker.C:
				lb.publish(Message{NodeID: lb.ID, Metrics: []Metric{
					NewProcessed(int(atomic.LoadInt32(&processed))),
					NewQueued(len(lb.InRequests)),
				}})
			}
		}
	}()

	for _, target := range lb.Targets {
		go func(target Target) {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case response := <-target.OutResponses:
					if !send(ctx, lb.InResponses, response) {
						return
					}
					atomic.AddInt32(&processed, 1)
				}
			}
		}(target)
	}
}

func (lb *LoadBalancer) Reset() {
	lb.InRequests, lb.InResponses, lb.Targets = nil, nil, nil
}

func (lb *LoadBalancer) GetMetrics() []Metric {
	return []Metric{NewProcessed(0), NewQueued(0)}
}
