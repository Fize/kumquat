package observability

type Config struct {
	ServiceName  string
	OTLPEndpoint string
	OTLPInsecure bool
	SampleRate   float64
}
