package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/types"

	"mcp-by-go/internal/embedding"
)

type searchRequest struct {
	Query string `json:"query"`
}

type article struct {
	Title   string `json:"title"`
	Excerpt string `json:"excerpt"`
	URL     string `json:"url"`
}

type searchResponse struct {
	Results []article `json:"results"`
}

type searchHandler struct {
	indexARN string
	bedrock  *bedrockruntime.Client
	vectors  *s3vectors.Client
}

func (h searchHandler) handle(ctx context.Context, req searchRequest) (searchResponse, error) {
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return searchResponse{}, errors.New("query is required")
	}

	// 記事の登録時と同じモデルで質問をベクトル化する。
	vector, err := embedding.Embed(ctx, h.bedrock, query)
	if err != nil {
		return searchResponse{}, err
	}

	// 近いチャンクを最大 3 件、表示に必要なメタデータとともに取得する。
	output, err := h.vectors.QueryVectors(ctx, &s3vectors.QueryVectorsInput{
		IndexArn:       aws.String(h.indexARN),
		QueryVector:    &types.VectorDataMemberFloat32{Value: vector},
		TopK:           aws.Int32(3),
		ReturnMetadata: true,
	})
	if err != nil {
		return searchResponse{}, fmt.Errorf("query S3 Vectors: %w", err)
	}

	results := make([]article, 0, len(output.Vectors))
	for _, match := range output.Vectors {
		if match.Metadata == nil {
			return searchResponse{}, errors.New("search result is missing metadata")
		}

		// 登録時のドキュメントをフィールド名に対応させて読み戻す。
		var metadata struct {
			Title string `document:"title"`
			Body  string `document:"body"`
			URL   string `document:"url"`
		}
		if err := match.Metadata.UnmarshalSmithyDocument(&metadata); err != nil {
			return searchResponse{}, fmt.Errorf("decode search result metadata: %w", err)
		}

		results = append(results, article{
			Title:   metadata.Title,
			Excerpt: metadata.Body,
			URL:     metadata.URL,
		})
	}

	return searchResponse{Results: results}, nil
}

func main() {
	indexARN := os.Getenv("VECTOR_INDEX_ARN")
	if indexARN == "" {
		log.Fatal("VECTOR_INDEX_ARN is required")
	}

	cfg, err := config.LoadDefaultConfig(context.Background())
	if err != nil {
		log.Fatal(err)
	}

	// 初期化したクライアントをハンドラーに渡し、呼び出し間で再利用する。
	handler := searchHandler{
		indexARN: indexARN,
		bedrock:  bedrockruntime.NewFromConfig(cfg),
		vectors:  s3vectors.NewFromConfig(cfg),
	}
	// Lambda のリクエストを受け取るたびに handle が呼ばれる。
	lambda.Start(handler.handle)
}
