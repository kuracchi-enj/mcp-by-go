# CDK infrastructure

- `VectorStack` creates the S3 Vectors bucket and index for Qiita article chunks.
- `InfraStack` deploys the Go search Lambda and exposes it as an MCP tool through Amazon Bedrock AgentCore Gateway.

See [ART.md](../ART.md) for the Go build, deployment, and MCP verification steps.

From this directory, run `npm ci` for the TypeScript dependencies and `npm run build` to check the CDK app. After building the Go Lambda binary, run `cdkd synth InfraStack` to generate the CloudFormation template locally.
