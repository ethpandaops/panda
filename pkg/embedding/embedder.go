package embedding

type Embedder interface {
	Embed(text string) ([]float32, error)

	EmbedQueryBatch(texts []string) ([][]float32, error)

	EmbedBatch(texts []string) ([][]float32, error)

	Close() error
}
