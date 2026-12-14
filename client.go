package main

import (
	"context"
	"sync"
	"time"

	"github.com/lithammer/shortuuid/v3"
)

const (
	NumRequests     = 1000
	RequestInterval = 10 * time.Millisecond
	metricsInterval = 100 * time.Millisecond
)

type Client struct {
	ID       string
	Type     string
	Position Position

	outRequests  chan Request
	outResponses chan Response
	publish      func(Message)
}

func NewClient(publish func(Message)) *Client {
	return &Client{ID: shortuuid.New(), Type: ClientType, publish: publish}
}

func (c *Client) GetID() string          { return c.ID }
func (c *Client) GetType() string        { return c.Type }
func (c *Client) GetPosition() Position  { return c.Position }
func (c *Client) SetPosition(p Position) { c.Position = p }

func (c *Client) SetOutChannels(requests chan Request, responses chan Response) {
	c.outRequests = requests
	c.outResponses = responses
}

func (c *Client) Run(ctx context.Context, wg *sync.WaitGroup, finished func()) {
	if c.outRequests == nil {
		return
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(RequestInterval)
		defer ticker.Stop()
		for i := 0; i < NumRequests; i++ {
			if !send(ctx, c.outRequests, Request{SentAt: time.Now()}) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()

	go func() {
		defer wg.Done()
		defer finished()
		ticker := time.NewTicker(metricsInterval)
		defer ticker.Stop()
		var totalLatency time.Duration
		numResponses := 0
		for {
			select {
			case <-ctx.Done():
				return
			case response := <-c.outResponses:
				numResponses++
				totalLatency += time.Since(response.SentAt)
			case <-ticker.C:
				if numResponses == 0 {
					continue
				}
				c.publish(Message{NodeID: c.ID, Metrics: []Metric{
					NewNumResponses(numResponses),
					NewAvgLatency(int((totalLatency / time.Duration(numResponses)).Milliseconds())),
				}})
				if numResponses == NumRequests {
					return
				}
			}
		}
	}()
}

func (c *Client) Reset() {
	c.outRequests, c.outResponses = nil, nil
}

func (c *Client) GetMetrics() []Metric {
	return []Metric{NewNumResponses(0), NewAvgLatency(0)}
}
