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
