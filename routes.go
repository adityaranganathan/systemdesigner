package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"github.com/gorilla/mux"
)

func RegisterRoutes(store *SystemStore, development bool) *mux.Router {
	router := mux.NewRouter()
	router.HandleFunc("/api/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}).Methods(http.MethodGet)
	router.HandleFunc("/api/systems", func(w http.ResponseWriter, _ *http.Request) {
		system, err := store.create()
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		writeJSON(w, http.StatusCreated, CreateSystemResponse{ID: system.ID})
	}).Methods(http.MethodPost)

	system := router.PathPrefix("/api/systems/{systemID}").Subrouter()
	system.HandleFunc("", store.systemHandler(getSystem)).Methods(http.MethodGet)
	system.HandleFunc("/start", store.systemHandler(func(s *System, _ *http.Request, _ []byte) (int, any) {
		if err := s.start(store.ctx, store.slots); err != nil {
			return http.StatusServiceUnavailable, err
		}
		return http.StatusOK, nil
	})).Methods(http.MethodPut)
	system.HandleFunc("/metrics", store.metricsHandler(development)).Methods(http.MethodGet)
	system.HandleFunc("/nodes", store.systemHandler(createNode)).Methods(http.MethodPost)
	system.HandleFunc("/nodes/{nodeID}", store.systemHandler(updateNode)).Methods(http.MethodPatch)
	system.HandleFunc("/nodes", store.systemHandler(deleteNodes)).Methods(http.MethodDelete)
	system.HandleFunc("/edges", store.systemHandler(createEdge)).Methods(http.MethodPost)
	system.HandleFunc("/edges", store.systemHandler(deleteEdges)).Methods(http.MethodDelete)
	return router
}

type CreateSystemResponse struct {
	ID string `json:"id"`
}

type GetSystemResponse struct {
	ID    string         `json:"id"`
	Nodes []NodeResponse `json:"nodes"`
	Edges []EdgeResponse `json:"edges"`
}

type NodeResponse struct {
	ID       string       `json:"id"`
	Position Position     `json:"position"`
	Data     DataResponse `json:"data"`
}

type DataResponse struct {
	Type    string   `json:"type"`
	Metrics []Metric `json:"metrics"`
}

type EdgeResponse struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Target string `json:"target"`
}

func (s *SystemStore) systemHandler(handle func(*System, *http.Request, []byte) (int, any)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Method == http.MethodPost || r.Method == http.MethodPatch {
			var err error
			body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
			if err != nil {
				http.Error(w, "could not read request body", http.StatusBadRequest)
				return
			}
		}
		system := s.acquire(mux.Vars(r)["systemID"])
		if system == nil {
			http.Error(w, "system not found", http.StatusNotFound)
			return
		}

		status, result := func() (int, any) {
			defer system.mu.Unlock()
			return handle(system, r, body)
		}()
		if err, ok := result.(error); ok {
			http.Error(w, err.Error(), status)
			return
		}
		writeJSON(w, status, result)
	}
}

func getSystem(s *System, _ *http.Request, _ []byte) (int, any) {
	response := GetSystemResponse{
		ID:    s.ID,
		Nodes: make([]NodeResponse, 0, len(s.nodeStore)),
		Edges: make([]EdgeResponse, 0, len(s.edgeStore)),
	}
	for _, node := range s.nodeStore {
		response.Nodes = append(response.Nodes, nodeResponse(node))
	}
	for _, edge := range s.edgeStore {
		response.Edges = append(response.Edges, edgeResponse(edge))
	}
	return http.StatusOK, response
}

func nodeResponse(node Node) NodeResponse {
	return NodeResponse{
		ID:       node.GetID(),
		Position: node.GetPosition(),
		Data:     DataResponse{Type: node.GetType(), Metrics: node.GetMetrics()},
	}
}

func edgeResponse(edge Edge) EdgeResponse {
	return EdgeResponse{ID: edge.ID, Source: edge.SourceID, Target: edge.TargetID}
}

func createNode(s *System, _ *http.Request, data []byte) (int, any) {
	var body struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return http.StatusBadRequest, err
	}
	node, err := s.AddNode(body.Type)
	if err != nil {
		return http.StatusBadRequest, err
	}
	return http.StatusCreated, nodeResponse(node)
}

func updateNode(s *System, r *http.Request, data []byte) (int, any) {
	node := s.nodeStore[mux.Vars(r)["nodeID"]]
	if node == nil {
		return http.StatusNotFound, errors.New("node not found")
	}
	var body struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return http.StatusBadRequest, err
	}
	if body.X < -1e7 || body.X > 1e7 || body.Y < -1e7 || body.Y > 1e7 {
		return http.StatusBadRequest, errors.New("node position is out of range")
	}
	node.SetPosition(Position{X: int(body.X), Y: int(body.Y)})
	return http.StatusOK, nil
}

func deleteNodes(s *System, r *http.Request, _ []byte) (int, any) {
	for _, id := range r.URL.Query()["id"] {
		s.DeleteNode(id)
	}
	return http.StatusOK, nil
}

func createEdge(s *System, _ *http.Request, data []byte) (int, any) {
	var body struct {
		Source string `json:"source"`
		Target string `json:"target"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return http.StatusBadRequest, err
	}
	edge, err := s.AddEdge(body.Source, body.Target)
	if err != nil {
		return http.StatusBadRequest, err
	}
	return http.StatusCreated, edgeResponse(edge)
}

func deleteEdges(s *System, r *http.Request, _ []byte) (int, any) {
	for _, id := range r.URL.Query()["id"] {
		delete(s.edgeStore, id)
	}
	return http.StatusOK, nil
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	if body == nil {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("write response: %v", err)
	}
}
