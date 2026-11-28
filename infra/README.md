# CDKインフラ

このディレクトリは、Goの検索LambdaとMCPのエンドポイントをデプロイするTypeScriptのCDKアプリ。

| スタック | リソース |
| --- | --- |
| [`VectorStack`](lib/vector-stack.ts) | S3 Vectorsのベクトルバケットと `qiita-articles` インデックス |
| [`InfraStack`](lib/infra-stack.ts) | Goの検索Lambda `mcp-by-go-search` と Amazon Bedrock AgentCore Gateway |

[`bin/infra.ts`](bin/infra.ts) が `VectorStack` のインデックスARNを `InfraStack` に渡す。検索Lambdaは、その値を環境変数 `VECTOR_INDEX_ARN` から読み込む。

Goの `bootstrap` をリポジトリルートの `dist/search` にビルドしてから、このディレクトリでCDKアプリを確認する。

```bash
npm ci
npm run build
cdkd synth InfraStack
```

Goのビルド、デプロイ順、記事の登録、MCPの呼び出し方は [ルートのREADME](../README.md) を参照。段階ごとの実装と検証ログは [ART.md](../ART.md) にある。
