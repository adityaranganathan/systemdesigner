package main

import (
	"context"
	"math/rand"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lithammer/shortuuid/v3"
)

const (
	MaxRoutines         = 20
	ProcessingTimeLower = 300
	ProcessingTimeUpper = 600
)

type Server struct {
	ID       string
	Type     string
	Position Position

	InRequests  chan Request
	InResponses chan Response
	publish     func(Message)
}

func NewServer(publish func(Message)) *Server {
	return &Server{ID: shortuuid.New(), Type: ServerType, publish: publish}
}

func (s *Server) GetID() string          { return s.ID }
func (s *Server) GetType() string        { return s.Type }
func (s *Server) GetPosition() Position  { return s.Position }
func (s *Server) SetPosition(p Position) { s.Position = p }

func (s *Server) SetInChannels(requests chan Request, responses chan Response) {
	s.InRequests = requests
	s.InResponses = responses
}

func (s *Server) Run(ctx context.Context, wg *sync.WaitGroup, _ func()) {
	if s.InRequests == nil {
		return
	}
	var active, processed int32
	wg.Add(MaxRoutines + 1)
	for i := 0; i < MaxRoutines; i++ {
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case request := <-s.InRequests:
					atomic.AddInt32(&active, 1)
					if !s.process(ctx, request) {
						return
					}
					atomic.AddInt32(&active, -1)
					atomic.AddInt32(&processed, 1)
				}
			}
		}()
	}

	go func() {
		defer wg.Done()
		ticker := time.NewTicker(metricsInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.publish(Message{NodeID: s.ID, Metrics: []Metric{
					NewProcessed(int(atomic.LoadInt32(&processed))),
					NewQueued(len(s.InRequests)),
					NewUtilisation(int(atomic.LoadInt32(&active)) * 100 / MaxRoutines),
				}})
			}
		}
	}()
}

func (s *Server) process(ctx context.Context, request Request) bool {
	delay := rand.Intn(ProcessingTimeUpper-ProcessingTimeLower+1) + ProcessingTimeLower
	timer := time.NewTimer(time.Duration(delay) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return send(ctx, s.InResponses, Response{SentAt: request.SentAt})
	}
}

func (s *Server) Reset() {
	s.InRequests, s.InResponses = nil, nil
}

func (s *Server) GetMetrics() []Metric {
	return []Metric{NewProcessed(0), NewQueued(0), NewUtilisation(0)}
}
