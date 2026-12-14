package main

func DefaultSystem() *System {
	system := NewSystem()
	client, _ := system.AddNode(ClientType)
	client.SetPosition(Position{X: 400, Y: 425})
	balancer, _ := system.AddNode(LoadBalancerType)
	balancer.SetPosition(Position{X: 700, Y: 425})
	system.AddEdge(client.GetID(), balancer.GetID())
	for _, y := range []int{225, 425, 625} {
		server, _ := system.AddNode(ServerType)
		server.SetPosition(Position{X: 1050, Y: y})
		system.AddEdge(balancer.GetID(), server.GetID())
	}
	return system
}
