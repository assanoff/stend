package templates

type VisualizationViewModel struct {
	SessionID        string
	SessionName      string
	SrcHeader        string
	DestHeader       string
	AvailableHeaders []string
	Graph            string
	Nodes            []string
	RequestCount     int
	ProxyCount       int
	HasData          bool
}
