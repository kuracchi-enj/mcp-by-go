# mcp-by-go

Qiitaの公開記事を意味の近さで検索し、本文の抜粋と出典URLを返すMCPツール。検索処理をGoのAWS Lambdaで実装し、Amazon Bedrock AgentCore Gatewayから呼び出せるようにしている。

実装を一から進める手順と検証結果は [ART.md](ART.md) にまとめている。

## 構成

| コード | 役割 |
| --- | --- |
| [`cmd/ingest`](cmd/ingest) | QiitaのMarkdownを見出しで分割し、ベクトルと本文・出典URLをS3 Vectorsに保存する |
| [`cmd/search`](cmd/search) | 質問文をベクトル化してS3 Vectorsを検索し、近いチャンクを最大3件返すGo Lambda |
| [`internal/embedding`](internal/embedding) | 登録と検索の両方で Amazon Titan Text Embeddings V2 を使い、1,024次元のベクトルを作る |
| [`infra`](infra) | S3 Vectors、Lambda、AgentCore Gatewayを定義するTypeScriptのCDKアプリ |

MCPクライアントから `qiita-search___search_articles` を呼ぶと、GatewayがGo Lambdaに質問を渡す。LambdaはBedrockで質問をベクトル化し、S3 Vectorsの検索結果をGatewayに返す。

## クローンから試す

Go 1.27.4、Node.js 24 / npm、cdkdを使う。AWSで試すときは、東京リージョン（`ap-northeast-1`）で使える認証情報と、デプロイ・ベクトル登録に必要な権限も用意する。最後のMCP呼び出し例では `uvx` を使う。

### 1. ビルドとCDKの合成

```bash
git clone https://github.com/kuracchi-enj/mcp-by-go.git
cd mcp-by-go

mkdir -p dist/search
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
  go build -tags lambda.norpc -o dist/search/bootstrap ./cmd/search

(cd infra && npm ci && cdkd synth InfraStack)
```

### 2. デプロイ

対象のAWSアカウントとリージョンでcdkdを初めて使う場合は、先に `cdkd bootstrap --region ap-northeast-1` で保存先を用意できる。

リポジトリのルートから実行する。

```bash
(
  cd infra &&
  cdkd deploy VectorStack --region ap-northeast-1 &&
  cdkd deploy InfraStack --region ap-northeast-1
)
```

### 3. Qiitaの記事を登録

S3コンソールで `qiita-articles` インデックスのARNを確認する。記事には、YAMLフロントマターに `id` と `title` が入った公開記事のMarkdownを使う。

```bash
index_arn='ここにインデックスARNを入れる'
AWS_REGION=ap-northeast-1 go run ./cmd/ingest --index-arn "$index_arn" \
  '/path/to/qiita_articles/public/記事タイトル.md'
```

自分のQiita記事を使う場合は、[`cmd/ingest/main.go`](cmd/ingest/main.go) の出典URLにあるユーザー名を変更する。Markdownのパスは複数渡せる。

### 4. MCPツールで検索

デプロイ出力の `InfraStack.GatewayUrl` を使う。呼び出し元のIAMユーザーやロールには、`InfraStack.GatewayArn` に対する `bedrock-agentcore:InvokeGateway` 権限が必要。

```bash
gateway_url='ここにGatewayUrlを入れる'
uvx awscurl --service bedrock-agentcore --region ap-northeast-1 \
  -X POST \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'MCP-Protocol-Version: 2025-11-25' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"qiita-search___search_articles","arguments":{"query":"cdkdのデプロイ時間を確認するには？"}}}' \
  "$gateway_url"
```

`result.content[0].text` に、検索結果の `title`、`excerpt`、`url` を含むJSON文字列が入る。Lambdaを直接呼ぶ例やローカル検証については [ART.md](ART.md) を参照。
