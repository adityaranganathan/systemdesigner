package main

import (
	"context"
	"errors"
	"sync"
	"time"
)

const (
	maxSystems = 128
	maxRuns    = 8
	idleTTL    = 30 * time.Minute
)

type SystemStore struct {
	ctx      context.Context
	mu       sync.Mutex
	systems  map[string]*System
	slots    chan struct{}
	socketMu sync.Mutex
	sockets  sync.WaitGroup
}

func NewSystemStore(ctx context.Context) *SystemStore {
	return &SystemStore{
		ctx:     ctx,
		systems: make(map[string]*System),
		slots:   make(chan struct{}, maxRuns),
	}
}

func (s *SystemStore) create() (*System, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.systems) >= maxSystems {
		s.expireLocked(time.Now())
	}
	if len(s.systems) >= maxSystems || s.ctx.Err() != nil {
		return nil, errors.New("cannot create a system right now. Try again shortly")
	}
	system := DefaultSystem()
	s.systems[system.ID] = system
	return system, nil
}

// acquire keeps an expiry check from removing a system during a request.
// The caller unlocks the system before doing any network I/O.
func (s *SystemStore) acquire(id string) *System {
	s.mu.Lock()
	defer s.mu.Unlock()
	system := s.systems[id]
	if system != nil {
		system.mu.Lock()
		now := time.Now()
		if system.sockets == 0 && now.Sub(system.lastUsed) >= idleTTL {
			system.stop()
			delete(s.systems, id)
			system.mu.Unlock()
			return nil
		}
		system.lastUsed = now
	}
	return system
}

func (s *SystemStore) expireLocked(now time.Time) {
	for id, system := range s.systems {
		system.mu.Lock()
		if system.sockets == 0 && now.Sub(system.lastUsed) >= idleTTL {
			system.stop()
			delete(s.systems, id)
		}
		system.mu.Unlock()
	}
}

func (s *SystemStore) maintain() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			s.mu.Lock()
			s.expireLocked(now)
			s.mu.Unlock()
		}
	}
}

func (s *SystemStore) wait() {
	s.socketMu.Lock()
	s.socketMu.Unlock()
	s.sockets.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, system := range s.systems {
		system.mu.Lock()
		system.stop()
		system.mu.Unlock()
	}
}
