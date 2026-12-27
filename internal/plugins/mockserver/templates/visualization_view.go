package templates

// VisualizationViewModel is what the request flow page shows of a session.
type VisualizationViewModel struct {
	SessionID        string
	SrcHeader        string
	DestHeader       string
	AvailableHeaders []string
	Graph            string
	Nodes            []string
	RequestCount     int
	ProxyCount       int
	HasData          bool
}
