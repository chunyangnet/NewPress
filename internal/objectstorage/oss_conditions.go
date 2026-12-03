package objectstorage

import (
	"context"
	"io"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	ossretry "github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/retry"
)

func ossConditionAttempt(options *oss.Options) {
	options.RetryMaxAttempts = oss.Ptr(1)
	options.Retryer = ossretry.NopRetryer{}
}

func (b *ossBackend) CheckFileCreate(ctx context.Context) error {
	if err := checkFileAccess(ctx); err != nil {
		return err
	}
	family := storageConditionEndpointFamily(b.profile.Endpoint)
	if b.profile.Provider != "oss" || family != "" && family != "oss" {
		return &OperationError{"此连接未声明 OSS 原生禁止覆盖契约，无法安全创建文件"}
	}
	// OSS explicitly ignores forbid-overwrite for Enabled AND Suspended buckets.
	// The declaration requires configuration to stay disabled between this check
	// and the PUT; the service cannot make those two requests atomic.
	if b.profile.FileConditions != "create" {
		return &OperationError{"OSS 禁止覆盖上传须明确声明条件创建，并保证上传期间桶版本控制持续关闭"}
	}
	requestCtx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	result, err := b.client.GetBucketVersioning(requestCtx, &oss.GetBucketVersioningRequest{Bucket: oss.Ptr(b.bucket)},
		ossConditionAttempt, func(options *oss.Options) {
			options.HttpClient = bucketVersioningHTTPClient{client: b.httpClient}
		})
	if accessErr := checkFileAccess(ctx); accessErr != nil {
		return accessErr
	}
	if err := requestCtx.Err(); err != nil {
		return err
	}
	if err != nil {
		return &OperationError{"无法确认 OSS 桶版本控制状态；请核对读取版本配置的权限与服务响应"}
	}
	if oss.ToString(result.VersionStatus) != "" {
		return &OperationError{"OSS 桶已启用或暂停版本控制，不能保证禁止覆盖上传；请使用从未启用版本控制的桶"}
	}
	return nil
}

func (b *ossBackend) PutIfAbsent(ctx context.Context, key string, body io.ReadSeeker, info ObjectInfo) error {
	if err := validateStorageUpload(key, body, info); err != nil {
		return err
	}
	requestCtx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	if err := b.CheckFileCreate(ctx); err != nil {
		return err
	}
	if err := checkFileAccess(ctx); err != nil {
		return err
	}
	_, err := b.client.PutObject(requestCtx, &oss.PutObjectRequest{
		Bucket: oss.Ptr(b.bucket), Key: oss.Ptr(key), Body: body,
		ContentLength: oss.Ptr(info.Size), ContentType: oss.Ptr(info.ContentType),
		Metadata: storageMetadata(info), ForbidOverwrite: oss.Ptr("true"),
	}, ossConditionAttempt)
	return sdkConditionError(requestCtx, "条件上传", err, ErrTargetExists)
}

func (b *ossBackend) CheckFileMove(ctx context.Context) error {
	if err := checkFileAccess(ctx); err != nil {
		return err
	}
	return &OperationError{"OSS 未提供已确认的按来源 ETag 条件删除，无法安全移动；仍可复制到支持禁止覆盖的目标"}
}

func (b *ossBackend) DeleteIfMatch(ctx context.Context, _ string, _ ObjectInfo) error {
	return b.CheckFileMove(ctx)
}
