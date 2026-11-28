どうもこんにちは。

今回は、久々にAI関連の記事を書こうかなと思います。
試したいやつがあったんですよね。これです。

https://dev.classmethod.jp/articles/s3-vectors-hybrid-search/

S3 Vectorsの全文検索とハイブリッド検索。
一年以上前かなぁ、S3 Vectorsが出たのって。その時から少しずつ触っていて、今では弊社の開発チームのナレッジをRAGにして検索できるようなシステムを構築しています。

で、今回は「**S3 Vectors + Lambda Event Functions + Bedrock AgentCore Gateway**」の構成でRAG MCPサーバーを作ってみました。
今回使うのは、質問文と記事のチャンクをベクトル化して、意味の近いチャンクを探すベクトル類似検索です。

で、今回は検索を担当するLambdaをGoで書いてみました。

# 今回、検索LambdaにGoを使った理由

Goを選ぶときに重視したのが「型安全」です。今回の検索処理では、質問文は`string`、ベクトルは`[]float32`で扱います。たとえば、数値の配列を渡すところに質問文を渡すコードを書くと、Goのコンパイラがエラーを出します。TypeScriptでも、質問文とベクトルにそれぞれ型を付ければ、同じようにビルド時の型チェックで気づけます。

では、実際にLambdaへ質問を送ったときはどうなるんでしょうか。たとえば、Bedrock AgentCore GatewayからはLambdaに次のようなJSONが届きます。

```json
{"query":"cdkdのデプロイ時間を調べたい"}
```

以下の例では、入力をチェックして、前後の空白を取り除いた質問文を返します。

## Goで受け取る場合

```go
type searchRequest struct {
	Query string `json:"query"`
}

func handle(req searchRequest) (string, error) {
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return "", errors.New("query is required")
	}
	return query, nil
}

func main() {
	lambda.Start(handle)
}
```

`json:"query"`は、JSONの`query`をGoの`Query`フィールドに対応づける指定です。Lambdaのライブラリは、届いたJSONを `searchRequest`に読み込んでから`handle`を呼びます。ここで`Query`が`string`だと分かるので、たとえば数値の`123`が届いたら読み込みの時点でエラーになります。`handle`の中では、文字列の中身が空かどうかをチェックしています。

## TypeScriptで受け取る場合

TypeScriptでも`event: { query: string }`と書けば、関数の中で`event.query`を文字列として扱えます。この型注釈はビルド時に消えるので、届いた値が本当に文字列かどうかは、実行時に`typeof`などで確認します。たとえば、こんな書き方です。

```ts
export async function handler(event: unknown): Promise<string> {
  if (
    typeof event !== 'object' ||
    event === null ||
    !('query' in event) ||
    typeof event.query !== 'string'
  ) {
    throw new Error('query must be a string');
  }

  const query = event.query.trim();
  if (query === '') {
    throw new Error('query is required');
  }
  return query;
}
```

`unknown`は、外から来た値の型がまだ分からない、という意味です。上のコードでは、`event`がオブジェクトで、`query`が文字列だと確認してから`trim()`を呼びます。

| 届いたJSON | Goの例 | TypeScriptの例 |
| --- | --- | --- |
| `{"query":"cdkdのデプロイ時間を調べたい"}` | 構造体に読み込み、質問文を返す | `typeof`のチェックを通り、質問文を返す |
| `{"query":123}` | JSONの読み込み時にエラー | ハンドラーの`typeof`チェックでエラー |
| `{"query":"   "}` | 構造体に読み込み、空白を除くと空なのでエラー | 型のチェックを通り、空白を除くと空なのでエラー |

僕が今回Goで扱いやすいと感じたのは、**コード中で使う構造体の定義を、Lambdaが受け取ったJSONの型チェックにも使える**ところです。質問文の長さなど、受け付ける内容のルールはアプリのコードで、誰が検索を呼び出せるかはIAMで扱います。

デプロイするときは、GoのコードをLinux ARM64向けの`bootstrap`という実行ファイルにビルドし、CDKのアセットとして `provided.al2023`のLambdaに渡します。TypeScriptで書くなら、たとえばesbuildで依存ライブラリごとJavaScriptにまとめ、Node.jsランタイムがその中の`handler`を呼ぶ形にできます。

:::note
Ruby, Python畑で生きてきた僕にとっては馴染みのなさすぎる言語なんですが、触ってみるとGoおもしろ！って思いました。
TypeScriptの時は、面白いっていう感覚にはならなかったんですよね。（これは個人の感想だよ。）
:::

# では早速Go！

（Goだけに...）

## 進め方

手元ではGo、Node.js / npm、Docker、cdkd、AWS CLI、jqを使います。Dockerは`cdkd local`を動かす前に起動しておきます。
AWS上での検証は東京リージョン（`ap-northeast-1`）で行うので、デプロイや各APIの実行に使うAWS認証情報も用意しておきます。

今回は、以下のような流れで進めていきます。

1. Goで作られたLambdaをローカルで動かす
2. ドキュメントを読むためのGoプログラムを作る
3. ドキュメントの本文をセクションごとのチャンクに分けて、チャンクごとに取得できるGoプログラムを作る
4. Bedrockを呼び出して、チャンクをベクトル化する
5. S3 Vectorsにドキュメントを登録する
6. Goで作られたLambdaからS3 Vectorsに検索を投げる
7. AgentCore Gatewayを繋げてMCP経由で検索を投げる

今回題材にするドキュメントは、自分が書いているQiitaの記事をRAG検索の対象にしていきます。

:::note
Qiitaから公開記事を同期しました。
:::

## まずはドキュメントの固定の記事情報を返すロジックをローカルで作ってみる

:::note
段階的に進めていくので、ここではRAG, MCPは出てきません。
適当なリクエストをGoのプログラムへ投げた時に、ちゃんと想定通りの戻り値が返ってくるよね。っていうことを確かめます。
:::

### 1. Goモジュールを作る

ターミナルで以下を実行します。

```bash
# 今いるディレクトリを mcp-by-go という名前のGoモジュールとして初期化する
go mod init mcp-by-go
```

これを実行すると、`go.mod`というファイルが作成されます。内容はこんな感じ。

```mod
module mcp-by-go

go 1.27.4
```

:::note
Node.jsの`package.json`のようなものらしいですね。
:::

### 2. Goプログラムを書く

次に、ターミナルで以下を実行します。

```bash
mkdir -p cmd/search
```

:::note
`cmd`ディレクトリ配下に`search`ディレクトリを置くのは、Goの慣習らしいです。
実行できるGoプログラムを置くときによく使うっぽい。
:::

次に、ターミナルで以下を実行します。

```bash
touch cmd/search/main.go
```

以下のコードをこのファイルに貼り付けます。

```go
// package main は、このコードを実行可能なプログラムとしてビルドするための宣言。
package main

import (
	"errors"
	"strings"

	"github.com/aws/aws-lambda-go/lambda"
)

// Lambdaが受け取るJSONの形。
// json:"query" は、JSONの "query" をGoの Query フィールドに対応させる。
type searchRequest struct {
	Query string `json:"query"`
}

// 検索結果1件分。各フィールドは右側の名前でJSONに出力される。
type article struct {
	Title   string `json:"title"`
	Excerpt string `json:"excerpt"`
	URL     string `json:"url"`
}

// Lambdaが返すJSONの形。
// []article は記事を複数入れられるスライスで、JSONでは配列になる。
type searchResponse struct {
	Results []article `json:"results"`
}

// handle は質問を受け取り、検索結果とエラーを返す。
func handle(req searchRequest) (searchResponse, error) {
	// 前後の空白を取り除いた結果が空なら、入力エラーを返す。
	// "   " のように空白だけの質問もここで弾く。
	if strings.TrimSpace(req.Query) == "" {
		return searchResponse{}, errors.New("query is required")
	}

	// 現段階では、質問に内容があれば固定の記事を1件返す。
	return searchResponse{
		Results: []article{
			{
				Title:   "cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！",
				Excerpt: "cdkdでリソースごとのデプロイ時間を確認する方法を紹介した記事。",
				URL:     "https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e",
			},
		},
	}, nil // 2つ目の戻り値が nil なら、エラーなし。
}

func main() {
	// handle を登録し、Lambdaの呼び出しを待ち受ける。
	lambda.Start(handle)
}
```

### 3. ビルドする

ターミナルで以下を実行していきます。

```bash
# 今いるディレクトリ以下のGoコードを、Go標準の書式にそろえる
go fmt ./...
# 依存パッケージを取得
go mod tidy
```

:::note
`go fmt`っていうコマンドが、インデントや空白、空行などを整えてくれるらしい。めっちゃいいじゃんこれ。
:::

さらに以下を実行していきます。

```bash
mkdir -p dist/search
# Lambda用のbootstrapを作成
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
  go build -tags lambda.norpc -o dist/search/bootstrap ./cmd/search

file dist/search/bootstrap
```

これでひと段落。ここからはCDKでLambdaを定義し、ローカルで動かしていきます。


### 4. CDKの初期化

ターミナルで以下のコマンドを順に実行します。

```bash
mkdir infra
cd infra
npx --yes aws-cdk@latest init app --language typescript --generate-only
npm install
```

これでAWS CDKが使用可能な状態となります。

### 5. CDKスタックでLambdaを定義

ターミナルで以下のコマンドを実行します。

```bash
# まだinfraディレクトリにいる想定
touch lib/infra-stack.ts
```

そして、以下を記述します。

```ts
import * as path from 'node:path';
import { Stack, StackProps } from 'aws-cdk-lib';
import * as lambda from 'aws-cdk-lib/aws-lambda';
import { Construct } from 'constructs';

export class InfraStack extends Stack {
  constructor(scope: Construct, id: string, props?: StackProps) {
    super(scope, id, props);

    // Goの実行ファイルbootstrapをLambdaとして起動する。
    new lambda.Function(this, 'Search', {
      runtime: lambda.Runtime.PROVIDED_AL2023,
      architecture: lambda.Architecture.ARM_64,
      handler: 'bootstrap',
      code: lambda.Code.fromAsset(
        path.resolve(__dirname, '../../dist/search'),
      ),
    });
  }
}
```

### 6. cdkd localでローカル検証

ターミナルで以下を実行します。

```bash
# まだinfraディレクトリにいる想定
mkdir -p events
cat > events/search.json <<'JSON'
{"query":"cdkdのリソースごとのデプロイ時間を確認するには？"}
JSON

cdkd synth InfraStack
cdkd local invoke InfraStack/Search --event events/search.json
```

以下のような結果が返ってくればローカル検証は成功です。

```bash
% cdkd local invoke InfraStack/Search --event events/search.json
Synthesizing CDK app...
Target: InfraStack/Search14E54FC3 (provided.al2023)
Starting container (image=public.ecr.aws/lambda/provided:al2023, port=59843)...
24 Nov 2026 16:17:05,365 [INFO] (rapid) exec '/var/runtime/bootstrap' (cwd=/var/task, handler=)
START RequestId: xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxx Version: $LATEST
24 Nov 2026 16:17:05,641 [INFO] (rapid) INIT START(type: on-demand, phase: init)
24 Nov 2026 16:17:05,641 [INFO] (rapid) The extension's directory "/opt/extensions" does not exist, assuming no extensions to be loaded.
24 Nov 2026 16:17:05,641 [INFO] (rapid) Starting runtime without AWS_SESSION_TOKEN , Expected?: false
24 Nov 2026 16:17:05,662 [INFO] (rapid) INIT RTDONE(status: success)
24 Nov 2026 16:17:05,662 [INFO] (rapid) INIT REPORT(durationMs: 21.558000)
24 Nov 2026 16:17:05,662 [INFO] (rapid) INVOKE START(requestId: xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxx)
24 Nov 2026 16:17:05,664 [INFO] (rapid) INVOKE RTDONE(status: success, produced bytes: 0, duration: 1.758000ms)
END RequestId: xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxx
REPORT RequestId: xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxx  Init Duration: 0.16 ms  Duration: 23.55 ms      Billed Duration: 24 ms   Memory Size: 128 MB     Max Memory Used: 128 MB
{"results":[{"title":"cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！","excerpt":"cdkdでリソースごとのデプロイ時間を確認する方法を紹介した記事。","url":"https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e"}]}
```

:::note
`cdkd local`、良い。
AWS上にデプロイしなくても動作検証できるんだもん。
:::

## ファイルの中身を読むGoのプログラムを作る

ここはGoのプログラムに変更を加えるだけです。

### 1. Goのプログラムを書く

ターミナルで以下を実行します。

```bash
cd .. # infraからプロジェクトルートへ戻る
mkdir -p cmd/ingest
touch cmd/ingest/main.go
```

作成した`cmd/ingest/main.go`に以下のコードを記述します。

```go
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/adrg/frontmatter"
)

type articleMetadata struct {
	ID      string `yaml:"id"`
	Title   string `yaml:"title"`
	Private bool   `yaml:"private"`
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run ./cmd/ingest <article.md>")
	}

	file, err := os.Open(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	defer file.Close()

	// 先頭の YAML を記事情報に読み込み、残りを Markdown 本文として扱う。
	var metadata articleMetadata
	body, err := frontmatter.Parse(file, &metadata)
	if err != nil {
		log.Fatal(err)
	}
	if metadata.Private || metadata.ID == "" || metadata.Title == "" {
		log.Fatal("対象は記事IDとタイトルがある公開記事")
	}

	fmt.Printf("ID: %s\n", metadata.ID)
	fmt.Printf("タイトル: %s\n", metadata.Title)
	fmt.Printf("URL: https://qiita.com/kuracchi_enj/items/%s\n", metadata.ID)
	fmt.Printf("本文: %dバイト\n", len(body))
}
```

### 2. 整形して依存パッケージを追加する

ターミナルで以下を実行していきます。

```bash
# 依存パッケージを追加する
go get github.com/adrg/frontmatter
# ingestのGoコードを、Go標準の書式にそろえる
go fmt ./cmd/ingest
```

### 3. Goのプログラムを実行してみる

さらに以下を実行していきます。

```bash
# 記事IDとタイトルを持つQiitaの公開記事Markdownのファイルパスを引数で渡してあげる
go run ./cmd/ingest \
  "$HOME/qiita_articles/public/cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！.md"
```

以下のような出力結果が出てくればOKです。

```bash
ID: 2e911d5a8b1253dd4b6e
タイトル: cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！
URL: https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e
本文: 7597バイト
```

## 記事をセクションごとに分けて結果を出力するプログラムを作る

### 1. Goのプログラムを書く

ターミナルで以下を実行します。

```bash
touch cmd/ingest/sections.go
```

`cmd/ingest/sections.go`に、以下のコードを記述します。

```go
package main

import (
	"bytes"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

type section struct {
	Heading string
	Text    string
}

func splitSections(body []byte) []section {
	// Markdown を構文木にすると、コードブロック内の # を見出しと誤認しない。
	doc := goldmark.DefaultParser().Parse(text.NewReader(body))
	var sections []section
	start := 0
	heading := "導入"

	appendSection := func(end int) {
		content := bytes.TrimSpace(body[start:end])
		if len(content) > 0 {
			sections = append(sections, section{
				Heading: heading,
				Text:    string(content),
			})
		}
	}

	// 最上位の見出しを境に、元の Markdown の範囲を切り出す。
	for node := doc.FirstChild(); node != nil; node = node.NextSibling() {
		h, ok := node.(*ast.Heading)
		if !ok || h.Lines().Len() == 0 {
			continue
		}

		lines := h.Lines()
		textStart := lines.At(0).Start
		// 見出しの文字位置から行頭に戻り、次のチャンクの開始位置にする。
		lineStart := bytes.LastIndexByte(body[:textStart], '\n') + 1

		appendSection(lineStart)
		start = lineStart
		heading = string(bytes.TrimSpace(lines.Value(body)))
	}

	// 最後の見出し以降も追加する。見出し前の本文は「導入」になる。
	appendSection(len(body))
	return sections
}
```

さらに、`cmd/ingest/main.go`の`func main() {}`の中の一番下に、以下を記述します。

```go
for i, part := range splitSections(body) {
	fmt.Printf("%s#%04d %s (%dバイト)\n",
		metadata.ID, i+1, part.Heading, len(part.Text))
}
```

### 2. 整形して依存パッケージを追加する

ターミナルで以下を実行していきます。

```bash
# 依存パッケージを追加する
go get github.com/yuin/goldmark
# ingestのGoコードを、Go標準の書式にそろえる
go fmt ./cmd/ingest
```

### 3. Goのプログラムを実行してみる

さらに以下を実行していきます。

```bash
# 記事IDとタイトルを持つQiitaの公開記事Markdownのファイルパスを引数で渡してあげる
go run ./cmd/ingest \
  "$HOME/qiita_articles/public/cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！.md"
```

以下のような出力結果が返ってくればOKです。

```bash
ID: 2e911d5a8b1253dd4b6e
タイトル: cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！
URL: https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e
本文: 7597バイト
2e911d5a8b1253dd4b6e#0001 導入 (1708バイト)
2e911d5a8b1253dd4b6e#0002 cdkd deploy時にかかった時間を確認する方法 (1583バイト)
2e911d5a8b1253dd4b6e#0003 cdkd deploy時にリソースごとにかかった時間を確認する方法 (3783バイト)
2e911d5a8b1253dd4b6e#0004 まとめ (515バイト)
```

これで、引数で指定した記事をセクションごとに分割して、内容まで取得することができました。
これで、セクションの内容ごとにチャンクすることができるということが証明されました。

## Bedrockを呼び出して、チャンクをベクトル化する

指定した記事の特定のチャンクだけ、ベクトル化してみようと思います。
今回、ベクトル化に使うのは、Amazon Titan Text Embeddings V2というモデルです。

### 1. Bedrockを呼ぶプログラムを作成する

ターミナルで以下を実行します。

```bash
mkdir -p internal/embedding
```

ディレクトリが作成されたら、以下を実行します。

```bash
go get github.com/aws/aws-sdk-go-v2/config github.com/aws/aws-sdk-go-v2/service/bedrockruntime
```

これでプログラムの作成に必要なライブラリを取得することができているはず。

### 2. Goのプログラムを書く

ターミナルで以下を実行します。

```bash
touch internal/embedding/titan.go
```

`internal/embedding/titan.go`に、以下のコードを記述します。

```go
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
```

### 3. ファイルの中身を読むプログラム`cmd/ingest/main.go`を更新する

`cmd/ingest/main.go`をチャンクをベクトル化するためのコードに置き換えます。以下を上書きで貼り付けます。

```go
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/adrg/frontmatter"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"

	"mcp-by-go/internal/embedding"
)

type articleMetadata struct {
	ID      string `yaml:"id"`
	Title   string `yaml:"title"`
	Private bool   `yaml:"private"`
}

func main() {
	embedFirst := flag.Bool("embed", false, "先頭のチャンクをBedrockでベクトル化する")
	flag.Parse()

	if flag.NArg() != 1 {
		log.Fatal("usage: go run ./cmd/ingest [--embed] <article.md>")
	}

	file, err := os.Open(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	defer file.Close()

	// 先頭の YAML を記事情報に読み込み、残りを Markdown 本文として扱う。
	var metadata articleMetadata
	body, err := frontmatter.Parse(file, &metadata)
	if err != nil {
		log.Fatal(err)
	}
	if metadata.Private || metadata.ID == "" || metadata.Title == "" {
		log.Fatal("対象は記事IDとタイトルがある公開記事")
	}

	fmt.Printf("ID: %s\n", metadata.ID)
	fmt.Printf("タイトル: %s\n", metadata.Title)
	fmt.Printf("URL: https://qiita.com/kuracchi_enj/items/%s\n", metadata.ID)
	fmt.Printf("本文: %dバイト\n", len(body))

	sections := splitSections(body)
	for i, part := range sections {
		fmt.Printf("%s#%04d %s (%dバイト)\n",
			metadata.ID, i+1, part.Heading, len(part.Text))
	}

	// --embed がなければ、チャンクの表示だけで終了する。
	if !*embedFirst {
		return
	}
	if len(sections) == 0 {
		log.Fatal("ベクトル化できる本文がない")
	}

	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatal(err)
	}

	client := bedrockruntime.NewFromConfig(cfg)
	vector, err := embedding.Embed(ctx, client, sections[0].Text)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf("ベクトル: %s#0001 (%d次元)\n", metadata.ID, len(vector))
}

```

### 4. ベクトル化を実行する

ターミナルで以下を実行します。

```bash
AWS_REGION=ap-northeast-1 go run ./cmd/ingest --embed \
  "$HOME/qiita_articles/public/cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！.md"
```

:::note
`--embed`オプションで、ベクトル化を実行するようにしたので、`--embed`オプションをつけて実行します。
:::

出力結果で、以下のような結果が返ってきます。

```bash
ID: 2e911d5a8b1253dd4b6e
タイトル: cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！
URL: https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e
本文: 7597バイト
2e911d5a8b1253dd4b6e#0001 導入 (1708バイト)
2e911d5a8b1253dd4b6e#0002 cdkd deploy時にかかった時間を確認する方法 (1583バイト)
2e911d5a8b1253dd4b6e#0003 cdkd deploy時にリソースごとにかかった時間を確認する方法 (3783バイト)
2e911d5a8b1253dd4b6e#0004 まとめ (515バイト)
ベクトル: 2e911d5a8b1253dd4b6e#0001 (1024次元)
```

Bedrockから返った `embedding` は数値の配列です。Goのコードで配列の長さを調べているので、上の出力で1024次元のベクトルができたことが分かります。

## S3 Vectorsに1024次元のベクトルを保存する場所を作る

### 1. バケットとインデックスを用意する

ここでは、S3 Vectorsのベクトルバケットとインデックスをデプロイします。
ターミナルで以下を実行します。

```bash
touch infra/lib/vector-stack.ts
```

このファイルに以下のコードを記述します。

```ts
import { CfnOutput, Stack, StackProps } from 'aws-cdk-lib';
import { CfnIndex, CfnVectorBucket } from 'aws-cdk-lib/aws-s3vectors';
import { Construct } from 'constructs';

export class VectorStack extends Stack {
  constructor(scope: Construct, id: string, props?: StackProps) {
    super(scope, id, props);

    // ベクトルを保存する入れ物を先に作り、そのARNをインデックスに渡す。
    const bucket = new CfnVectorBucket(this, 'ArticleVectorBucket');
    // 検索対象のベクトルを入れるインデックスを作る。
    const index = new CfnIndex(this, 'ArticleIndex', {
      indexName: 'qiita-articles',
      vectorBucketArn: bucket.attrVectorBucketArn,
      dataType: 'float32',
      dimension: 1024,
      distanceMetric: 'cosine',
      metadataConfiguration: {
        // 本文は検索結果に含めるが、絞り込み条件には使わない。
        nonFilterableMetadataKeys: ['body'],
      },
    });

    new CfnOutput(this, 'VectorIndexArn', { value: index.attrIndexArn });
  }
}
```

:::note
Amazon Titan Text Embeddings V2モデルの出力に合わせて、データタイプを`float32`、次元を`1024`に指定しています。
距離尺度についてはコサインを使います。
コサイン距離は、2つのベクトルの向きの近さを測る方法です。

たとえば `[1, 0]` と `[2, 0]` は同じ向きなので、2つのベクトルのなす角は0度、`cosθ` は1で、コサイン距離は0になります。
:::

### 2. CDKアプリ（infra/bin/infra.ts）にスタックを登録する

`infra/bin/infra.ts`に以下を追記します。

```ts
// インポートに追加
import { VectorStack } from '../lib/vector-stack';

// ファイル末尾に追加
new VectorStack(app, 'VectorStack');
```

### 3. デプロイする

cdkdでデプロイしていきます。
ターミナルで以下を実行しましょう。

```bash
cd infra
cdkd synth VectorStack
cdkd diff VectorStack --region ap-northeast-1
cdkd deploy VectorStack --region ap-northeast-1
```

`✓ Deployment completed successfully`が出てきていればデプロイ成功です。

:::note
cdkdのログを見ると、ベクトルバケットの作成にはSDK、インデックスの作成にはCloud Control APIを使っていました。

```bash
% cdkd events VectorStack --run 20261125T165746592Z-xxxxxxxx
Events for run 20261125T165746592Z-xxxxxxxx (VectorStack, ap-northeast-1)
  2026-11-25T16:57:46.592Z  RUN_STARTED  deploy  ap-northeast-1  cdkd 0.368.0
  2026-11-25T16:57:47.497Z  RESOURCE_STARTED  ArticleVectorBucket (AWS::S3Vectors::VectorBucket)  CREATE  [sdk]
  2026-11-25T16:57:48.059Z  RESOURCE_SUCCEEDED  ArticleVectorBucket (AWS::S3Vectors::VectorBucket)  CREATE  [sdk]  562ms
  2026-11-25T16:57:48.060Z  RESOURCE_STARTED  ArticleIndex (AWS::S3Vectors::Index)  CREATE  [cc-api]
  2026-11-25T16:57:49.711Z  RESOURCE_SUCCEEDED  ArticleIndex (AWS::S3Vectors::Index)  CREATE  [cc-api]  1651ms
  2026-11-25T16:57:50.145Z  RUN_FINISHED  SUCCEEDED  3474ms  +2/~0/-0
```

:::

## デプロイしたS3 Vectorsにドキュメントを登録する

### 1. S3 VectorsのGo SDKを追加する

プロジェクトルートに戻って、Go SDKを追加します。

```bash
cd ..
go get github.com/aws/aws-sdk-go-v2/service/s3vectors@v1.18.0
```

### 2. S3 Vectorsへドキュメントを登録するプログラムを書く

追加できたら、`cmd/ingest/main.go`を以下のコードに置き換えます。

```go
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/adrg/frontmatter"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"

	"mcp-by-go/internal/embedding"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/document"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/types"
)

type articleMetadata struct {
	ID      string `yaml:"id"`
	Title   string `yaml:"title"`
	Private bool   `yaml:"private"`
}

func main() {
	embedFirst := flag.Bool("embed", false, "先頭のチャンクをBedrockでベクトル化する")
	indexARN := flag.String("index-arn", "", "先頭のチャンクを書き込むS3 VectorsインデックスのARN")
	flag.Parse()

	if flag.NArg() != 1 {
		log.Fatal("usage: go run ./cmd/ingest [--embed] <article.md>")
	}

	file, err := os.Open(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	defer file.Close()

	// 先頭の YAML を記事情報に読み込み、残りを Markdown 本文として扱う。
	var metadata articleMetadata
	body, err := frontmatter.Parse(file, &metadata)
	if err != nil {
		log.Fatal(err)
	}
	if metadata.Private || metadata.ID == "" || metadata.Title == "" {
		log.Fatal("対象は記事IDとタイトルがある公開記事")
	}

	fmt.Printf("ID: %s\n", metadata.ID)
	fmt.Printf("タイトル: %s\n", metadata.Title)
	fmt.Printf("URL: https://qiita.com/kuracchi_enj/items/%s\n", metadata.ID)
	fmt.Printf("本文: %dバイト\n", len(body))

	sections := splitSections(body)
	for i, part := range sections {
		fmt.Printf("%s#%04d %s (%dバイト)\n",
			metadata.ID, i+1, part.Heading, len(part.Text))
	}

	// 指定なしは表示のみ。--embed または ARN 指定時は先頭をベクトル化する。
	if !*embedFirst && *indexARN == "" {
		return
	}
	if len(sections) == 0 {
		log.Fatal("ベクトル化できる本文がない")
	}

	ctx := context.Background()
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		log.Fatal(err)
	}

	client := bedrockruntime.NewFromConfig(cfg)
	vector, err := embedding.Embed(ctx, client, sections[0].Text)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf("ベクトル: %s#0001 (%d次元)\n", metadata.ID, len(vector))

	if *indexARN == "" {
		return
	}

	key := metadata.ID + "#0001"
	part := sections[0]
	vectorClient := s3vectors.NewFromConfig(cfg)

	_, err = vectorClient.PutVectors(ctx, &s3vectors.PutVectorsInput{
		IndexArn: aws.String(*indexARN),
		Vectors: []types.PutInputVector{
			{
				Key:  aws.String(key),
				Data: &types.VectorDataMemberFloat32{Value: vector},
				// 検索結果に使う情報を SDK が扱うドキュメント形式にする。
				Metadata: document.NewLazyDocument(map[string]any{
					"article_id": metadata.ID,
					"title":      metadata.Title,
					"heading":    part.Heading,
					"url":        "https://qiita.com/kuracchi_enj/items/" + metadata.ID,
					"body":       part.Text,
				}),
			},
		},
	})
	if err != nil {
		log.Fatalf("S3 Vectorsへの登録に失敗: %v", err)
	}

	fmt.Printf("S3 Vectorsに登録: %s\n", key)
}
```

### 3. いざ登録！

S3コンソールで作成したベクトルバケットを開き、`qiita-articles` インデックスのARNを確認します。下の `index_arn` にそのARNを入れて、プロジェクトルートで実行します。同じターミナルであれば、後の手順でもこの変数を使えます。

```bash
go fmt ./cmd/ingest

index_arn='ここにインデックスARNを入れる'
AWS_REGION=ap-northeast-1 go run ./cmd/ingest --index-arn "$index_arn" \
  "$HOME/qiita_articles/public/cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！.md"
```

以下のような出力結果が出てきていればOKです。

```bash
ID: 2e911d5a8b1253dd4b6e
タイトル: cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！
URL: https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e
本文: 7597バイト
2e911d5a8b1253dd4b6e#0001 導入 (1708バイト)
2e911d5a8b1253dd4b6e#0002 cdkd deploy時にかかった時間を確認する方法 (1583バイト)
2e911d5a8b1253dd4b6e#0003 cdkd deploy時にリソースごとにかかった時間を確認する方法 (3783バイト)
2e911d5a8b1253dd4b6e#0004 まとめ (515バイト)
ベクトル: 2e911d5a8b1253dd4b6e#0001 (1024次元)
S3 Vectorsに登録: 2e911d5a8b1253dd4b6e#0001
```

### 4. 登録したベクトルのメタデータを取得する

ターミナルで以下を実行します。

```bash
aws s3vectors get-vectors \
  --region ap-northeast-1 \
  --index-arn "$index_arn" \
  --keys '2e911d5a8b1253dd4b6e#0001' \
  --return-metadata \
  --query 'vectors[0].{key:key,heading:metadata.heading,url:metadata.url,bodyChars:length(metadata.body)}'
```

出力結果に以下のようなものが出てくればOKです。

```json
{
    "key": "2e911d5a8b1253dd4b6e#0001",
    "heading": "導入",
    "url": "https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e",
    "bodyChars": 704
}
```

## LambdaからS3 Vectorsへ質問を送り、検索してみる

次はAWS CLIからではなく、LambdaからS3 Vectorsへ質問を投げます。

### 1. GoのプログラムからQueryVectors関数を呼ぶ

`cmd/search/main.go`のコードを以下のように記述します。

```go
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
```

### 2. 再度ビルドする

ターミナルで以下を実行します。

```bash
go fmt ./cmd/search
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
  go build -tags lambda.norpc -o dist/search/bootstrap ./cmd/search
```

これでbootstrapが再度作成されます。

### 3. ローカルのLambdaからデプロイ済みのS3 Vectorsへ検索を投げる

先ほど設定した `index_arn` を使い、Lambdaに渡す環境変数を一時ファイルに書き出します。

```bash
cd infra
local_env=$(mktemp)
jq -n --arg arn "$index_arn" \
  '{Parameters:{VECTOR_INDEX_ARN:$arn}}' > "$local_env"
```

次に、ターミナルで以下を実行します。

```bash
AWS_REGION=ap-northeast-1 cdkd local invoke InfraStack/Search \
  --event events/search.json \
  --env-vars "$local_env"
```

以下のように出力結果が返ってくればOKです。

```bash
Synthesizing CDK app...
Target: InfraStack/Search14E54FC3 (provided.al2023)
Starting container (image=public.ecr.aws/lambda/provided:al2023, port=55676)...
26 Nov 2026 14:52:37,880 [INFO] (rapid) exec '/var/runtime/bootstrap' (cwd=/var/task, handler=)
START RequestId: xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx Version: $LATEST
26 Nov 2026 14:52:38,261 [INFO] (rapid) INIT START(type: on-demand, phase: init)
26 Nov 2026 14:52:38,261 [INFO] (rapid) The extension's directory "/opt/extensions" does not exist, assuming no extensions to be loaded.
26 Nov 2026 14:52:38,262 [INFO] (rapid) Starting runtime without AWS_SESSION_TOKEN , Expected?: false
26 Nov 2026 14:52:38,288 [INFO] (rapid) INIT RTDONE(status: success)
26 Nov 2026 14:52:38,288 [INFO] (rapid) INIT REPORT(durationMs: 27.411000)
26 Nov 2026 14:52:38,288 [INFO] (rapid) INVOKE START(requestId: xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx)
END RequestId: xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx
REPORT RequestId: xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx  Init Duration: 0.09 ms  Duration: 1610.18 ms    Billed Duration: 1611 ms Memory Size: 128 MB     Max Memory Used: 128 MB
26 Nov 2026 14:52:39,871 [INFO] (rapid) INVOKE RTDONE(status: success, produced bytes: 0, duration: 1582.527000ms)
{"results":[{"title":"cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！","excerpt":"どうもこんにちは。\n\n最近のAWSの検証はなんでもかんでもcdkd。くらっちです。じゃん。\n\n先日ね、こんな記事を執筆しました。\n\nhttps://qiita.com/kuracchi_enj/items/bc6fb6161b211951217d\n\nLWFにPythonきたぞっ！ってやつ。\nこの検証にもcdkdを使ってデプロイしておりまして。\n\ncdkdでのデプロイ、めっちゃ速いんですよね。どのくらい速いかっていうと、\n\nCDKの場合、`cdk deploy`実行開始して、「よし、トイレに行くぞ」と思って立ち上がり、トイレに行って、コーヒーを淹れて、椅子に座って、PCを見て、「ちょうど終わったかな」ってなるところ\n\ncdkdの場合、`cdkd deploy`実行開始して、「よし、トイレに行くぞ」と思って立ち上がり、トイレに行こうとすると「え、もう終わったの？」ってなるレベルです。\n\n:::note\nマジです。\n:::\n\ncdkdはトイレにも行かせてくれない、水も飲ませてくれないくらい速いんです。\n\nで、上記でも紹介した、LWFの記事でもcdkdを使っているんですが、珍しく「長いなぁ」って思ったんですよね。で、トイレに行ったわけですよ。トイレから戻ってきたらデプロイが終わっていたわけで、「何のデプロイに時間かかってたんだろう？」って思ったんですよね。\n\nデプロイ時の出力には、リソースごとのデプロイ時間は出力されていないので、「どこかで見れないかなぁ」と思ってGitHubリポジトリを漁ってたんですよ。\n\nhttps://github.com/go-to-k/cdkd\n\nそしたらありました。","url":"https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e"}]}
```

うん、この記事の冒頭部分が全て検索されていますね。

## Lambdaをデプロイして、RAG検索を試す

### 1. S3 Vectors用スタックでインデックスのARNを読み取り可能にする

`infra/lib/vector-stack.ts`を以下のように更新します。

```ts
import { CfnOutput, Stack, StackProps } from 'aws-cdk-lib';
import { CfnIndex, CfnVectorBucket } from 'aws-cdk-lib/aws-s3vectors';
import { Construct } from 'constructs';

export class VectorStack extends Stack {
  // 別スタックから渡せるよう、作成したインデックスのARNを公開する。
  readonly indexArn: string;

  constructor(scope: Construct, id: string, props?: StackProps) {
    super(scope, id, props);

    // ベクトルを保存する入れ物を先に作り、そのARNをインデックスに渡す。
    const bucket = new CfnVectorBucket(this, 'ArticleVectorBucket');
    // 検索対象のベクトルを入れるインデックスを作る。
    const index = new CfnIndex(this, 'ArticleIndex', {
      indexName: 'qiita-articles',
      vectorBucketArn: bucket.attrVectorBucketArn,
      dataType: 'float32',
      dimension: 1024,
      distanceMetric: 'cosine',
      metadataConfiguration: {
        // 本文は検索結果に含めるが、絞り込み条件には使わない。
        nonFilterableMetadataKeys: ['body'],
      },
    });

    // この値を別スタックに渡すと、CDKがスタック間の参照を組み立てる。
    this.indexArn = index.attrIndexArn;
    new CfnOutput(this, 'VectorIndexArn', { value: this.indexArn });
  }
}
```

### 2. Lambda用のCDKスタックを定義

`infra/lib/infra-stack.ts`に以下を記述します。

```ts
import * as path from 'node:path';
import { ArnFormat, CfnParameter, Duration, Stack, StackProps } from 'aws-cdk-lib';
import * as iam from 'aws-cdk-lib/aws-iam';
import * as lambda from 'aws-cdk-lib/aws-lambda';
import { Construct } from 'constructs';

interface InfraStackProps extends StackProps {
  readonly indexArn: string;
}

export class InfraStack extends Stack {
  constructor(scope: Construct, id: string, props: InfraStackProps) {
    super(scope, id, props);

    // VectorStackが作ったインデックスを使うため、ARNを受け取る。
    const indexArn = props.indexArn;

    // Goの実行ファイルbootstrapをLambdaとして起動する。
    const search = new lambda.Function(this, 'Search', {
      functionName: 'mcp-by-go-search',
      runtime: lambda.Runtime.PROVIDED_AL2023,
      architecture: lambda.Architecture.ARM_64,
      handler: 'bootstrap',
      code: lambda.Code.fromAsset(
        path.resolve(__dirname, '../../dist/search'),
      ),
      timeout: Duration.seconds(15),
      memorySize: 256,
      environment: {
        VECTOR_INDEX_ARN: indexArn,
      },
    });

    // 埋め込み作成に使うTitanモデルだけを呼び出せるようにする。
    search.addToRolePolicy(new iam.PolicyStatement({
      actions: ['bedrock:InvokeModel'],
      resources: [this.formatArn({
        service: 'bedrock',
        account: '',
        resource: 'foundation-model',
        resourceName: 'amazon.titan-embed-text-v2:0',
        arnFormat: ArnFormat.SLASH_RESOURCE_NAME,
      })],
    }));

    // 検索先のインデックスだけを読み取れる権限を付ける。
    search.addToRolePolicy(new iam.PolicyStatement({
      actions: ['s3vectors:QueryVectors', 's3vectors:GetVectors'],
      resources: [indexArn],
    }));
  }
}
```

### 3. CDKアプリの記述を変更する

`infra/bin/infra.ts`を以下のように記述します。

```ts
#!/usr/bin/env node
import * as cdk from 'aws-cdk-lib/core';
import { InfraStack } from '../lib/infra-stack';
import { VectorStack } from '../lib/vector-stack';

const app = new cdk.App();
const vectorStack = new VectorStack(app, 'VectorStack');
// VectorStackのインデックスARNを渡す。CDKがスタック間の参照と依存順を設定する。
new InfraStack(app, 'InfraStack', {
  indexArn: vectorStack.indexArn,
});
```

### 4. デプロイする

ターミナルで以下のコマンドを実行してください。

```bash
cdkd synth InfraStack
cdkd deploy InfraStack --region ap-northeast-1
```

`✓ Deployment completed successfully`と出力されていればOKです。

### 5. デプロイしたLambdaを叩いて、RAG検索を実行

ターミナルで以下を実行します。

```bash
# infraディレクトリにいる想定
aws lambda invoke \
  --region ap-northeast-1 \
  --function-name mcp-by-go-search \
  --payload fileb://events/search.json \
  response.json
```

レスポンスを`response.json`に格納したので、ターミナルで以下を実行してみましょう。

```bash
jq . response.json
```

すると、以下のようなレスポンスが確認できます。

```json
{
  "results": [
    {
      "title": "cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！",
      "excerpt": "どうもこんにちは。\n\n最近のAWSの検証はなんでもかんでもcdkd。くらっちです。じゃん。\n\n先日ね、こんな記事を執筆しました。\n\nhttps://qiita.com/kuracchi_enj/items/bc6fb6161b211951217d\n\nLWFにPythonきたぞっ！ってやつ。\nこの検証にもcdkdを使ってデプロイしておりまして。\n\ncdkdでのデプロイ、めっちゃ速いんですよね。どのくらい速いかっていうと、\n\nCDKの場合、`cdk deploy`実行開始して、「よし、トイレに行くぞ」と思って立ち上がり、トイレに行って、コーヒーを淹れて、椅子に座って、PCを見て、「ちょうど終わったかな」ってなるところ\n\ncdkdの場合、`cdkd deploy`実行開始して、「よし、トイレに行くぞ」と思って立ち上がり、トイレに行こうとすると「え、もう終わったの？」ってなるレベルです。\n\n:::note\nマジです。\n:::\n\ncdkdはトイレにも行かせてくれない、水も飲ませてくれないくらい速いんです。\n\nで、上記でも紹介した、LWFの記事でもcdkdを使っているんですが、珍しく「長いなぁ」って思ったんですよね。で、トイレに行ったわけですよ。トイレから戻ってきたらデプロイが終わっていたわけで、「何のデプロイに時間かかってたんだろう？」って思ったんですよね。\n\nデプロイ時の出力には、リソースごとのデプロイ時間は出力されていないので、「どこかで見れないかなぁ」と思ってGitHubリポジトリを漁ってたんですよ。\n\nhttps://github.com/go-to-k/cdkd\n\nそしたらありました。",
      "url": "https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e"
    }
  ]
}
```

さっきと同じで、記事の冒頭部分が返ってきていることがわかります。

## S3 Vectorsに複数の記事を投入してRAG検索を試す

### 1. `cmd/ingest/main.go`を改修して、ドキュメントをS3 Vectorsへ投げるプログラムを書く

```go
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
```

### 2. S3 Vectorsへいってらっしゃい！

プロジェクトルートに戻って、まずは2記事を投入します。

```bash
cd ..
go fmt ./cmd/ingest

# Qiita記事はここに格納されています（お手元に合わせてくださいね）
article_dir="$HOME/qiita_articles/public"

AWS_REGION=ap-northeast-1 go run ./cmd/ingest --index-arn "$index_arn" \
  "$article_dir/cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！.md" \
  "$article_dir/【AWS】CloudWatch Omni、なんか良さそうなので触ってみた！.md"
```

`S3 Vectorsに登録`ってのが2件出てきていればOKです。

以下を実行して、指定の記事の指定のセクションが取得できるか確認します。

```bash
aws s3vectors get-vectors \
  --region ap-northeast-1 \
  --index-arn "$index_arn" \
  --keys '2e911d5a8b1253dd4b6e#0003' 'f771a426c68df7972ba4#0001' \
  --return-metadata \
  --query 'vectors[].{key:key,heading:metadata.heading,url:metadata.url}'
```

以下のような結果が返ってきていればOKです。

```bash
[
    {
        "key": "f771a426c68df7972ba4#0001",
        "heading": "導入",
        "url": "https://qiita.com/kuracchi_enj/items/f771a426c68df7972ba4"
    },
    {
        "key": "2e911d5a8b1253dd4b6e#0003",
        "heading": "cdkd deploy時にリソースごとにかかった時間を確認する方法",
        "url": "https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e"
    }
]
```

### 3. RAG検索を試す

`infra` に移動して、先ほどと同じ検索文で試します。

```bash
cd infra
aws lambda invoke \
  --region ap-northeast-1 \
  --function-name mcp-by-go-search \
  --payload fileb://events/search.json \
  response.json && jq . response.json
```

以下のような結果が返ってきます。

```json
{
  "results": [
    {
      "title": "cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！",
      "excerpt": "# まとめ\n\ncdkdは速いけど、どうしても遅くなるリソースはある！それは仕方ない！\n\nリソースごとに時間が把握できるのは、CI/CDでのデプロイ実行の時とかコストの計算しやすくなったりしていいんじゃないかなぁ。\n\nあとは、「今回のデプロイはこのリソースをデプロイするから時間かかるな、よし、トイレに行こう」という判断材料になりますね。\n\n以上！cdkd使ってみてください！",
      "url": "https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e"
    },
    {
      "title": "cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！",
      "excerpt": "どうもこんにちは。\n\n最近のAWSの検証はなんでもかんでもcdkd。くらっちです。じゃん。\n\n先日ね、こんな記事を執筆しました。\n\nhttps://qiita.com/kuracchi_enj/items/bc6fb6161b211951217d\n\nLWFにPythonきたぞっ！ってやつ。\nこの検証にもcdkdを使ってデプロイしておりまして。\n\ncdkdでのデプロイ、めっちゃ速いんですよね。どのくらい速いかっていうと、\n\nCDKの場合、`cdk deploy`実行開始して、「よし、トイレに行くぞ」と思って立ち上がり、トイレに行って、コーヒーを淹れて、椅子に座って、PCを見て、「ちょうど終わったかな」ってなるところ\n\ncdkdの場合、`cdkd deploy`実行開始して、「よし、トイレに行くぞ」と思って立ち上がり、トイレに行こうとすると「え、もう終わったの？」ってなるレベルです。\n\n:::note\nマジです。\n:::\n\ncdkdはトイレにも行かせてくれない、水も飲ませてくれないくらい速いんです。\n\nで、上記でも紹介した、LWFの記事でもcdkdを使っているんですが、珍しく「長いなぁ」って思ったんですよね。で、トイレに行ったわけですよ。トイレから戻ってきたらデプロイが終わっていたわけで、「何のデプロイに時間かかってたんだろう？」って思ったんですよね。\n\nデプロイ時の出力には、リソースごとのデプロイ時間は出力されていないので、「どこかで見れないかなぁ」と思ってGitHubリポジトリを漁ってたんですよ。\n\nhttps://github.com/go-to-k/cdkd\n\nそしたらありました。",
      "url": "https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e"
    },
    {
      "title": "cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！",
      "excerpt": "# cdkd deploy時にかかった時間を確認する方法\n\n```bash\nnpx cdkd events {スタック名} --region ap-northeast-1\n```\n\n出力はこんな感じ。\n\n```bash\n% npx cdkd events {スタック名} --region ap-northeast-1\nDeployment runs for {スタック名} (ap-northeast-1)\n  20261124T122922921Z-xxxxxxxx  deploy  SUCCEEDED  2026-11-24T12:29:22.921Z -> 2026-11-24T12:37:02.921Z  cdkd 0.368.0  82 events\n  20261122T172028814Z-yyyyyyyy  destroy  SUCCEEDED  2026-11-22T17:20:28.815Z -> 2026-11-22T17:40:18.613Z  cdkd 0.366.0  80 events\n  20261122T171153034Z-zzzzzzzz  deploy  SUCCEEDED  2026-11-22T17:11:53.034Z -> 2026-11-22T17:13:02.320Z  cdkd 0.366.0  12 events\n  20261122T170014657Z-aaaaaaaa  deploy  SUCCEEDED  2026-11-22T17:00:14.657Z -> 2026-11-22T17:01:16.957Z  cdkd 0.366.0  18 events\n  20261122T163355611Z-ssssssss  deploy  SUCCEEDED  2026-11-22T16:33:55.611Z -> 2026-11-22T16:37:03.964Z  cdkd 0.366.0  10 events\n  20261122T161017107Z-dddddddd  deploy  SUCCEEDED  2026-11-22T16:10:17.107Z -> 2026-11-22T16:16:43.492Z  cdkd 0.366.0  40 events\n  20261122T160224499Z-ffffffff  deploy  SUCCEEDED  2026-11-22T16:02:24.499Z -> 2026-11-22T16:02:25.185Z  cdkd 0.366.0  2 events\n  20261122T154038669Z-gggggggg  deploy  SUCCEEDED  2026-11-22T15:40:38.669Z -> 2026-11-22T15:41:07.763Z  cdkd 0.366.0  32 events\n```\n\n:::note\ndeploy結果だけじゃなくて、destroyの結果も出力してくれていました。\n:::\n\n一番左に記載されている、`20261124T122922921Z-xxxxxxxx`のような文字列をこの記事では「実行ID」と呼ぶことにしましょう。",
      "url": "https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e"
    }
  ]
}
```

3件取得できました！`cmd/search/main.go`の`QueryVectors`関数の引数で、`TopK: aws.Int32(3)`にしているので、最大3件返ってきているような感じです。

結果としては、3件目が質問の回答として使えそうですね。
1,2件目はトイレの話...

他の検索文で実行してみましょうか。

```bash
cat > events/search-omni.json <<'JSON'
{"query":"CloudWatch OmniでLambdaのエラーログを調べるには？"}
JSON

aws lambda invoke \
  --region ap-northeast-1 \
  --function-name mcp-by-go-search \
  --payload fileb://events/search-omni.json \
  response.json && jq . response.json
```

以下のような結果が返ってきました。

```json
{
  "results": [
    {
      "title": "【AWS】CloudWatch Omni、なんか良さそうなので触ってみた！",
      "excerpt": "どうもこんにちは。\n\n9月末くらいに、CloudWatch Omniという機能が提供開始されておりまして、「CloudWatch Omniと戯れたいなぁ...」と思いながら1ヶ月以上が経ってしまいまして...\nOmniさんもさぞ寂しい思いをしたことでしょう（絶対そんなことない）。\n\nhttps://aws.amazon.com/jp/blogs/news/introducing-amazon-cloudwatch-omni-ai-powered-observability-for-generative-ai-and-agentic-workloads/\n\nhttps://dev.classmethod.jp/articles/amazon-cloudwatch-omni-agent-observability/\n\n触ります。まずは準備して、記事を書きます。へい。\n\n公式の紹介ではAIエージェントのトレースや評価が目を引くのですが、最初から全部やろうとすると、Omniの前に準備でお腹いっぱいになりそうです。\n\nそこで今回は、**Lambdaから出したログをOmniで調査する**ところに絞ります。ログを出す側はAWS CDKで用意して、Omni側の初期設定はコンソールから進める構成です。\n\n:::note info\nこの記事は2026年11月1日時点の調査と、ハンズオンの準備をまとめたものです。\n手元では型検査、ローカルテスト、CDK synth、cdkdによるテンプレートの読込、cdkd bootstrapまで確認しています。スタックのデプロイとOmni上での検索は未実施のため、後半は実行時の手順として記載します。\n:::",
      "url": "https://qiita.com/kuracchi_enj/items/f771a426c68df7972ba4"
    },
    {
      "title": "【AWS】CloudWatch Omni、なんか良さそうなので触ってみた！",
      "excerpt": "# CloudWatch Omniってなに？\n\nCloudWatch Omniってなんぞ？って話なんですが、「**CloudWatchのログ・メトリクス・トレースを専用のUIとAIアシスタントで横断的に調査するための機能**」です。\n\n従来のCloudWatchとどう違うかというと、こんな感じです。\n\n| 観点 | 従来の利用方法 | Omniでの利用方法 |\n| --- | --- | --- |\n| UI | AWS Management Console、API | 専用Web UI、IDE拡張 |\n| 主な調査の進め方 | サービスごとの画面やクエリ | 同じ調査画面で複数のシグナルをたどる |\n| ログ・トレースの照会 | Logs Insightsなど | Omni SQL |\n| メトリクスの照会 | CloudWatchメトリクスなど | PromQL |\n| AIによる支援 | 各既存機能に応じた支援 | Omni agentによる自然言語調査 |\n\n従来は、ログを見て、メトリクスの画面に移って、必要ならトレースも開いて...という調べ方をしていました。Omniでは、こうしたデータを同じ調査の流れでたどれます。さらに「この時間帯に何が起きていた？」と自然言語で質問して、クエリの作成や調査を支援してもらえる。ヘェ〜。\n\nOmniを有効にしても、今までのCloudWatchの画面やアラームが使えなくなるわけではありません。既存のCloudWatchに集めたデータを、別の入口から調べられるようになるイメージです。\n\nhttps://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/cloudwatch-omni.html\n\nAIエージェントの評価もできますが、エージェントを作らないと使えない機能ではありません。今回は普通のLambdaのアプリケーションログから始めます。",
      "url": "https://qiita.com/kuracchi_enj/items/f771a426c68df7972ba4"
    },
    {
      "title": "【AWS】CloudWatch Omni、なんか良さそうなので触ってみた！",
      "excerpt": "# デプロイして、サンプルログを出す\n\nOmni側の準備ができたら、スタックをデプロイします。Omniの設定前にデプロイすることもできますが、ログを出したあとにどこを見ればよいか分かるよう、ここでは先にSpaceを準備する順番にしています。\n\n```bash\n% cdkd deploy CloudWatchOmniHandsonStack\nSynthesizing CDK app...\n\nDeploying stack: CloudWatchOmniHandsonStack\nA previous deploy of CloudWatchOmniHandsonStack failed and was automatically rolled back. The failed resource may be partially applied — revert it, or continue deploying to fix forward (a successful deploy clears this note).\nRevert it with: cdkd rollback CloudWatchOmniHandsonStack --revert-failed\nChanges: 4 to create, 0 to update, 0 to delete\nDeploying 4 resource(s) (DAG: 3 levels, max parallel: 20)\n[1/4] ✓ ApplicationLogsXXXXYYYY (AWS::Logs::LogGroup) created\n[2/4] ✓ FunctionRoleXXXXYYYY (AWS::IAM::Role) created\n[3/4] ✓ FunctionRoleDefaultPolicyXXXXYYYY (AWS::IAM::Policy) created\n[4/4] ✓ LogProducerXXXXYYYY (AWS::Lambda::Function) created\n\nDeployment Summary:\n  Stack: CloudWatchOmniHandsonStack\n  Created: 4\n  Updated: 0\n  Deleted: 0\n  Unchanged: 0\n  Duration: 12.00s\n\nOutputs:\n  CloudWatchOmniHandsonStack.FunctionName = CloudWatchOmniHandsonStack-LogProducerXXXXYYYY-xxxxyyyyzzzz\n  CloudWatchOmniHandsonStack.LogGroupName = /cdkd/CloudWatchOmniHandsonStack-ApplicationLogsXXXXYYYY-xxxxyyyyzzzz\n  CloudWatchOmniHandsonStack.DeploymentRegion = ap-northeast-1\n\n✓ Deployment completed successfully\n```\n\n:::note\n今回は、CDKスタックをcdkdを使ってデプロイしています。\nマジ速いので。爆速なので。CDKでリソース定義していれば、cdkdをインストールするだけで特に変更なしに使えます。\n:::\n\n出力される`FunctionName`と`LogGroupName`を控えておきましょう。\n\n続いて、サンプルを3パターン実行します。`FUNCTION_NAME`の値は、デプロイ結果の`FunctionName`に置き換えてください。\n\n```bash\nexport FUNCTION_NAME='CloudWatchOmniHandsonStack-LogProducerXXXXYYYY-xxxxyyyyzzzz'\nmkdir -p .local\n\naws lambda invoke --function-name \"$FUNCTION_NAME\" --payload fileb://events/success.json .local/success-response.json\naws lambda invoke --function-name \"$FUNCTION_NAME\" --payload fileb://events/warning.json .local/warning-response.json\naws lambda invoke --function-name \"$FUNCTION_NAME\" --payload fileb://events/error.json .local/error-response.json\n```\n\nイベントファイルの内容は、例えばエラー用ならこれだけです。\n\n```json:events/error.json\n{\"scenario\":\"error\"}\n```\n\nエラーのシナリオは意図的に失敗させています。Lambdaの呼び出しリクエスト自体が受け付けられると、関数が例外を投げてもAWS CLIの終了コードは0になる場合があります。終了コードだけで判断せず、`FunctionError`とレスポンスファイルを確認します。\n\n最初に見るのは、通常のCloudWatch Logsです。`LogGroupName`のロググループを開き、ログが届いているかを確認します。\n\n![スクリーンショット 2026-11-03 1.19.57.png](https://qiita-image-store.s3.ap-northeast-1.amazonaws.com/0/2711491/df94a9e7-94ed-46c1-9ef5-c0eaddf00fd4.png)\n\nJSON形式のLambdaログでは、`console.error({...})`へ渡したオブジェクトが`message`に入り、外側に`level`や`requestId`が付きます。以下は実測値ではなく、ログの形を説明するための例です。\n\n```json\n{\n  \"timestamp\": \"2026-11-01T00:00:00.000Z\",\n  \"level\": \"ERROR\",\n  \"message\": {\n    \"service\": \"omni-handson-orders\",\n    \"environment\": \"handson\",\n    \"requestId\": \"sample-request-id\",\n    \"scenario\": \"error\",\n    \"event\": \"order_failed\",\n    \"message\": \"Simulated payment failure\",\n    \"errorCode\": \"PAYMENT_SIMULATED_FAILURE\"\n  },\n  \"requestId\": \"sample-request-id\"\n}\n```\n\n`message`の中にも説明文用の`message`があるので、少しややこしいですね。外側はLambdaのログ形式、内側は今回のアプリが出したオブジェクトです。\n\nhttps://docs.aws.amazon.com/lambda/latest/dg/monitoring-cloudwatchlogs-logformat.html",
      "url": "https://qiita.com/kuracchi_enj/items/f771a426c68df7972ba4"
    }
  ]
}
```

今回は`CloudWatch OmniでLambdaのエラーログを調べるには？`という質問に対するクリティカルな検索結果は返ってきませんでしたね。
期待通りに検索できなかったってことは、パラメータを変えるなどのチューニングが必要になるわけです。

:::note
このRAGのチューニングは、次回の記事に回そうと思います。
この記事では、RAG MCPサーバーの構築が目標なのでね。
:::

## ここまで作ったRAGの仕組みをMCPサーバーとして動かす

### 1. CDKスタックにBedrock AgentCore Gatewayを追加する

`infra/lib/infra-stack.ts`に以下のコードを記述します。

```ts
import * as path from 'node:path';
import { ArnFormat, CfnOutput, CfnParameter, Duration, Stack, StackProps } from 'aws-cdk-lib';
import * as iam from 'aws-cdk-lib/aws-iam';
import * as lambda from 'aws-cdk-lib/aws-lambda';
import { Construct } from 'constructs';
import * as agentcore from 'aws-cdk-lib/aws-bedrockagentcore';

interface InfraStackProps extends StackProps {
  readonly indexArn: string;
}

export class InfraStack extends Stack {
  constructor(scope: Construct, id: string, props: InfraStackProps) {
    super(scope, id, props);

    // VectorStackが作ったインデックスを使うため、ARNを受け取る。
    const indexArn = props.indexArn;

    // Goの実行ファイルbootstrapをLambdaとして起動する。
    const search = new lambda.Function(this, 'Search', {
      functionName: 'mcp-by-go-search',
      runtime: lambda.Runtime.PROVIDED_AL2023,
      architecture: lambda.Architecture.ARM_64,
      handler: 'bootstrap',
      code: lambda.Code.fromAsset(
        path.resolve(__dirname, '../../dist/search'),
      ),
      timeout: Duration.seconds(15),
      memorySize: 256,
      environment: {
        VECTOR_INDEX_ARN: indexArn,
      },
    });

    // 埋め込み作成に使うTitanモデルだけを呼び出せるようにする。
    search.addToRolePolicy(new iam.PolicyStatement({
      actions: ['bedrock:InvokeModel'],
      resources: [this.formatArn({
        service: 'bedrock',
        account: '',
        resource: 'foundation-model',
        resourceName: 'amazon.titan-embed-text-v2:0',
        arnFormat: ArnFormat.SLASH_RESOURCE_NAME,
      })],
    }));

    // 検索先のインデックスだけを読み取れる権限を付ける。
    search.addToRolePolicy(new iam.PolicyStatement({
      actions: ['s3vectors:QueryVectors', 's3vectors:GetVectors'],
      resources: [indexArn],
    }));

    // MCPクライアントから接続する入口。呼び出し元はAWS IAMで認証する。
    const gateway = new agentcore.Gateway(this, 'SearchGateway', {
      gatewayName: 'mcp-by-go',
      authorizerConfiguration: agentcore.GatewayAuthorizer.usingAwsIam(),
      protocolConfiguration: new agentcore.McpProtocolConfiguration({
        supportedVersions: [agentcore.MCPProtocolVersion.MCP_2025_11_25],
      }),
    });

    const target = gateway.addLambdaTarget('SearchTarget', {
      gatewayTargetName: 'qiita-search',
      lambdaFunction: search,
      // MCPに公開するツール名と、受け付ける入力をJSON Schemaで定義する。
      toolSchema: agentcore.ToolSchema.fromInline([{
        name: 'search_articles',
        description: '質問に関連するQiita記事の本文抜粋と出典URLを返す。',
        inputSchema: {
          type: agentcore.SchemaDefinitionType.OBJECT,
          properties: {
            query: {
              type: agentcore.SchemaDefinitionType.STRING,
              description: 'Qiitaの記事から調べたい内容。',
            },
          },
          required: ['query'],
        },
      }]),
    });

    // GatewayにLambda実行権限を付け、対象リソース作成より先に反映する。
    search.grantInvoke(gateway.role).applyBefore(target);

    new CfnOutput(this, 'GatewayUrl', { value: gateway.gatewayUrl! });
    new CfnOutput(this, 'GatewayArn', { value: gateway.gatewayArn });
  }
}
```

### 2. CDKスタックをデプロイする

ターミナルで、以下を実行します。

```bash
# infraディレクトリにいる想定
cdkd synth InfraStack
cdkd deploy InfraStack --region ap-northeast-1
```

出力結果に`InfraStack.GatewayUrl`と`InfraStack.GatewayArn`が出力されていればOKです。

### 3. ターミナルでMCPサーバーに直接リクエストを投げてみる

ここでは `uvx` で `awscurl` を実行し、AWS Signature Version 4（SigV4）でリクエストに署名します。呼び出しに使うIAMユーザーやロールには、出力された `InfraStack.GatewayArn` に対する `bedrock-agentcore:InvokeGateway` 権限が必要です。

ターミナルで以下を実行します。

```bash
gateway_url='InfraStack.GatewayUrlの値を入れる'

# ターミナルで実行できる関数を定義
mcp_post() {
  uvx awscurl --service bedrock-agentcore --region ap-northeast-1 \
    -X POST \
    -H 'Content-Type: application/json' \
    -H 'Accept: application/json, text/event-stream' \
    -H 'MCP-Protocol-Version: 2025-11-25' \
    -d "$1" "$gateway_url"
}

# MCPサーバで呼び出せるツールのリストを取得
mcp_post '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}'
```

出力結果で以下のように、Bedrock AgentCore Gatewayで定義したツールスキーマ情報が返ってくればOKです。

```json
{
    "jsonrpc":"2.0",
    "id":1,
    "result":{
        "tools":[
            {
                "inputSchema":{
                    "type":"object",
                    "properties":{
                        "query":{
                            "description":"Qiitaの記事から調べたい内容。",
                            "type":"string"
                        }
                    },
                    "required":["query"]
                },
                "name":"qiita-search___search_articles",
                "description":"質問に関連するQiita記事の本文抜粋と出典URLを返す。"
            }
        ]
    }
}
```

次に、実際にツールを呼び出してみます。ツールスキーマの`name`に`qiita-search___search_articles`というツール名が記載されているので、これを使ってツールを呼びます。
ターミナルで以下を実行します。

```bash
mcp_post '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"qiita-search___search_articles","arguments":{"query":"cdkdのリソースごとのデプロイ時間を確認するには？"}}}'
```

以下のように、記事の内容が返ってくればOKです。

```json
{"jsonrpc":"2.0","id":2,"result":{"isError":false,"content":[{"type":"text","text":"{\"results\":[{\"title\":\"cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！\",\"excerpt\":\"# まとめ\\n\\ncdkdは速いけど、どうしても遅くなるリソースはある！それは仕方ない！\\n\\nリソースごとに時間が把握できるのは、CI/CDでのデプロイ実行の時とかコストの計算しやすくなったりしていいんじゃないかなぁ。\\n\\nあとは、「今回のデプロイはこのリソースをデプロイするから時間かかるな、よし、トイレに行こう」という判断材料になりますね。\\n\\n以上！cdkd使ってみてください！\",\"url\":\"https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e\"},{\"title\":\"cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！\",\"excerpt\":\"どうもこんにちは。\\n\\n最近のAWSの検証はなんでもかんでもcdkd。くらっちです。じゃん。\\n\\n先日ね、こんな記事を執筆しました。\\n\\nhttps://qiita.com/kuracchi_enj/items/bc6fb6161b211951217d\\n\\nLWFにPythonきたぞっ！ってやつ。\\nこの検証にもcdkdを使ってデプロイしておりまして。\\n\\ncdkdでのデプロイ、めっちゃ速いんですよね。どのくらい速いかっていうと、\\n\\nCDKの場合、`cdk deploy`実行開始して、「よし、トイレに行くぞ」と思って立ち上がり、トイレに行って、コーヒーを淹れて、椅子に座って、PCを見て、「ちょうど終わったかな」ってなるところ\\n\\ncdkdの場合、`cdkd deploy`実行開始して、「よし、トイレに行くぞ」と思って立ち上がり、トイレに行こうとすると「え、もう終わったの？」ってなるレベルです。\\n\\n:::note\\nマジです。\\n:::\\n\\ncdkdはトイレにも行かせてくれない、水も飲ませてくれないくらい速いんです。\\n\\nで、上記でも紹介した、LWFの記事でもcdkdを使っているんですが、珍しく「長いなぁ」って思ったんですよね。で、トイレに行ったわけですよ。トイレから戻ってきたらデプロイが終わっていたわけで、「何のデプロイに時間かかってたんだろう？」って思ったんですよね。\\n\\nデプロイ時の出力には、リソースごとのデプロイ時間は出力されていないので、「どこかで見れないかなぁ」と思ってGitHubリポジトリを漁ってたんですよ。\\n\\nhttps://github.com/go-to-k/cdkd\\n\\nそしたらありました。\",\"url\":\"https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e\"},{\"title\":\"cdkd deploy実行した時のリソースごとのデプロイ時間見たいなぁ...ん？見れるんかいっ！\",\"excerpt\":\"# cdkd deploy時にかかった時間を確認する方法\\n\\n```bash\\nnpx cdkd events {スタック名} --region ap-northeast-1\\n```\\n\\n出力はこんな感じ。\\n\\n```bash\\n% npx cdkd events {スタック名} --region ap-northeast-1\\nDeployment runs for {スタック名} (ap-northeast-1)\\n  20261124T122922921Z-xxxxxxxx  deploy  SUCCEEDED  2026-11-24T12:29:22.921Z -> 2026-11-24T12:37:02.921Z  cdkd 0.368.0  82 events\\n  20261122T172028814Z-yyyyyyyy  destroy  SUCCEEDED  2026-11-22T17:20:28.815Z -> 2026-11-22T17:40:18.613Z  cdkd 0.366.0  80 events\\n  20261122T171153034Z-zzzzzzzz  deploy  SUCCEEDED  2026-11-22T17:11:53.034Z -> 2026-11-22T17:13:02.320Z  cdkd 0.366.0  12 events\\n  20261122T170014657Z-aaaaaaaa  deploy  SUCCEEDED  2026-11-22T17:00:14.657Z -> 2026-11-22T17:01:16.957Z  cdkd 0.366.0  18 events\\n  20261122T163355611Z-ssssssss  deploy  SUCCEEDED  2026-11-22T16:33:55.611Z -> 2026-11-22T16:37:03.964Z  cdkd 0.366.0  10 events\\n  20261122T161017107Z-dddddddd  deploy  SUCCEEDED  2026-11-22T16:10:17.107Z -> 2026-11-22T16:16:43.492Z  cdkd 0.366.0  40 events\\n  20261122T160224499Z-ffffffff  deploy  SUCCEEDED  2026-11-22T16:02:24.499Z -> 2026-11-22T16:02:25.185Z  cdkd 0.366.0  2 events\\n  20261122T154038669Z-gggggggg  deploy  SUCCEEDED  2026-11-22T15:40:38.669Z -> 2026-11-22T15:41:07.763Z  cdkd 0.366.0  32 events\\n```\\n\\n:::note\\ndeploy結果だけじゃなくて、destroyの結果も出力してくれていました。\\n:::\\n\\n一番左に記載されている、`20261124T122922921Z-xxxxxxxx`のような文字列をこの記事では「実行ID」と呼ぶことにしましょう。\",\"url\":\"https://qiita.com/kuracchi_enj/items/2e911d5a8b1253dd4b6e\"}]}"}]}}
```

ちょっとみづらいですが、`result.content[0].text` に、記事の抜粋と出典URL付きの検索結果が3チャンク入っています。Lambdaを直接呼んだときの出力例と見比べると、同じ3チャンクが同じ順番で並んでいます。
これでMCPサーバー経由でRAG検索を実行することができました！

# まとめ

今回はGoを使って、型安全なMCPサーバの構築ができました。
Goの場合は、実装中にコンパイルエラーが出てきてくれるので、AIに実装させる場合でもSyntaxエラーを潰しやすいなぁと思っております。

:::note
TypeScriptでもできないことはないけど...自分で用意しなきゃなんですよね...
:::

ただ、一方で、MCP経由でRAG検索のプログラム（Lambda）が呼ばれるときの型検証という意味では、Bedrock AgentCore Gatewayの役割なので、そういう点ではGoでもTypeScriptでも違いはないのかなぁと思っています。

RubyやPythonのような動的型付け言語で実装するよりも、事前にコンパイルすることで方の検証ができると思うので、そういう点ではGoを使った方が良いのかなと思っていたり。うーん、もっと勉強しなきゃな。

# 検証に使用したGitHubリポジトリ

https://github.com/kuracchi-enj/mcp-by-go
