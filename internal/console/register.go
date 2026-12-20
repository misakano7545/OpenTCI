package console

func (s *Server) registerAll() {
	s.registerAuthRoutes()
	s.registerConfigRoutes()
	s.registerDeviceRoutes()
	s.registerGroupRoutes()
	s.registerImageRoutes()
	s.registerSystemRoutes()
	s.registerDashboardRoutes()
	s.registerNetworkRoutes()
	s.registerStorageRoutes()
	s.registerSSE()
}
