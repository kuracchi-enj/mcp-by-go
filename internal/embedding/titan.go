package embedding

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
)

const (
	// 登録時と検索時で同じモデルと次元数を使い、ベクトルを比較できるようにする。
	modelID    = "amazon.titan-embed-text-v2:0"
	dimensions = 1024
)

func Embed(ctx context.Context, client *bedrockruntime.Client, text string) ([]float32, error) {
	request := struct {
		InputText  string `json:"inputText"`
		Dimensions int    `json:"dimensions"`
	}{
		InputText:  text,
		Dimensions: dimensions,
	}

	// モデルが受け取る JSON に変換する。
	body, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("encode embedding request: %w", err)
	}

	output, err := client.InvokeModel(ctx, &bedrockruntime.InvokeModelInput{
		ModelId:     aws.String(modelID),
		ContentType: aws.String("application/json"),
		Body:        body,
	})
	if err != nil {
		return nil, fmt.Errorf("invoke Titan: %w", err)
	}

	var response struct {
		Embedding []float32 `json:"embedding"`
	}
	if err := json.Unmarshal(output.Body, &response); err != nil {
		return nil, fmt.Errorf("decode embedding response: %w", err)
	}
	// インデックスに指定した次元数と一致するか確認する。
	if len(response.Embedding) != dimensions {
		return nil, fmt.Errorf("expected %d dimensions, got %d", dimensions, len(response.Embedding))
	}

	return response.Embedding, nil
}
