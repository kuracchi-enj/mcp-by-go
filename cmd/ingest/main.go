package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/adrg/frontmatter"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/document"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/types"

	"mcp-by-go/internal/embedding"
)

type articleMetadata struct {
	ID      string `yaml:"id"`
	Title   string `yaml:"title"`
	Private bool   `yaml:"private"`
}

func main() {
	embedFirst := flag.Bool("embed", false, "各記事の先頭チャンクをベクトル化する")
	indexARN := flag.String("index-arn", "", "全チャンクを書き込むインデックスのARN")
	flag.Parse()

	if flag.NArg() == 0 {
		log.Fatal("usage: go run ./cmd/ingest [--embed] [--index-arn ARN] <article.md>...")
	}

	ctx := context.Background()
	var cfg aws.Config
	// 表示だけなら AWS の設定は不要。ベクトル化か登録を行うときに読み込む。
	if *embedFirst || *indexARN != "" {
		var err error
		cfg, err = config.LoadDefaultConfig(ctx)
		if err != nil {
			log.Fatal(err)
		}
	}

	for _, filename := range flag.Args() {
		if err := ingestArticle(ctx, cfg, filename, *embedFirst, *indexARN); err != nil {
			log.Fatalf("%s: %v", filename, err)
		}
	}
}

func ingestArticle(ctx context.Context, cfg aws.Config, filename string, embedFirst bool, indexARN string) error {
	file, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()

	// 先頭の YAML を記事情報に読み込み、残りを Markdown 本文として扱う。
	var metadata articleMetadata
	body, err := frontmatter.Parse(file, &metadata)
	if err != nil {
		return err
	}
	if metadata.Private || metadata.ID == "" || metadata.Title == "" {
		return errors.New("対象は記事IDとタイトルがある公開記事")
	}

	url := "https://qiita.com/kuracchi_enj/items/" + metadata.ID
	sections := splitSections(body)

	fmt.Printf("ID: %s\nタイトル: %s\nURL: %s\n本文: %dバイト\n",
		metadata.ID, metadata.Title, url, len(body))
	for i, part := range sections {
		fmt.Printf("%s#%04d %s (%dバイト)\n",
			metadata.ID, i+1, part.Heading, len(part.Text))
	}

	// 指定なしは表示のみ。--embed は先頭だけ、ARN 指定時は全チャンクを登録する。
	if !embedFirst && indexARN == "" {
		return nil
	}
	if len(sections) == 0 {
		return errors.New("ベクトル化できる本文がない")
	}

	bedrockClient := bedrockruntime.NewFromConfig(cfg)
	vectorClient := s3vectors.NewFromConfig(cfg)

	for i, part := range sections {
		key := fmt.Sprintf("%s#%04d", metadata.ID, i+1)
		vector, err := embedding.Embed(ctx, bedrockClient, part.Text)
		if err != nil {
			return fmt.Errorf("%s のベクトル化: %w", key, err)
		}
		fmt.Printf("ベクトル: %s (%d次元)\n", key, len(vector))

		if indexARN == "" {
			return nil // --embed の場合は先頭の1件で完了
		}

		_, err = vectorClient.PutVectors(ctx, &s3vectors.PutVectorsInput{
			IndexArn: aws.String(indexARN),
			Vectors: []types.PutInputVector{{
				Key:  aws.String(key),
				Data: &types.VectorDataMemberFloat32{Value: vector},
				// 検索結果に使う情報を SDK が扱うドキュメント形式にする。
				Metadata: document.NewLazyDocument(map[string]any{
					"article_id": metadata.ID,
					"title":      metadata.Title,
					"heading":    part.Heading,
					"url":        url,
					"body":       part.Text,
				}),
			}},
		})
		if err != nil {
			return fmt.Errorf("%s のS3 Vectorsへの登録: %w", key, err)
		}
	}

	fmt.Printf("S3 Vectorsに登録: %s (%dチャンク)\n\n", metadata.ID, len(sections))
	return nil
}
