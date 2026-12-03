package openrouter

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/agentstation/starport/internal/inference"
	"github.com/stretchr/testify/require"
)

func TestEncodeEmbeddingWritesTheRequestedFormat(t *testing.T) {
	vector := []float32{0.1, -1.5, 3, 0}
	response := inference.EmbeddingResponse{
		Model: "openai/text-embedding-3-small",
		Data:  []inference.Embedding{{Index: 0, Vector: vector}},
	}

	t.Run("base64", func(t *testing.T) {
		request, err := DecodeEmbedding(strings.NewReader(
			`{"model":"openai/text-embedding-3-small","input":"hello","encoding_format":"base64"}`))
		require.NoError(t, err)
		encoded, err := json.Marshal(EncodeEmbedding(response, request.EncodingFormat))
		require.NoError(t, err)

		var wire struct {
			Data []struct {
				Embedding string `json:"embedding"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(encoded, &wire), "a base64 request gets a string vector")
		require.Len(t, wire.Data, 1)
		require.Equal(t, vector, decodeLittleEndianFloat32(t, wire.Data[0].Embedding))
	})

	for _, format := range []string{"", "float"} {
		t.Run("float "+format, func(t *testing.T) {
			encoded, err := json.Marshal(EncodeEmbedding(response, format))
			require.NoError(t, err)

			var wire struct {
				Data []struct {
					Embedding []float32 `json:"embedding"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(encoded, &wire))
			require.Len(t, wire.Data, 1)
			require.Equal(t, vector, wire.Data[0].Embedding)
		})
	}
}

// decodeLittleEndianFloat32 reads the OpenAI base64 embedding form.
func decodeLittleEndianFloat32(t *testing.T, encoded string) []float32 {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	require.Zero(t, len(raw)%4)
	vector := make([]float32, len(raw)/4)
	for i := range vector {
		vector[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
	}
	return vector
}
