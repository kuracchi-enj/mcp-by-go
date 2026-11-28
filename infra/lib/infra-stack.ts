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
