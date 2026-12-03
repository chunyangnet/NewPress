package objectstorage

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

var awsS3ConditionHost = regexp.MustCompile(`^s3(?:-fips)?(?:(?:[.-]|\.dualstack\.)[a-z]{2}(?:-[a-z0-9]+)+-[0-9]+)?\.amazonaws\.com(?:\.cn)?$`)

// Endpoint identity takes precedence over the provider selector. An operator
// cannot turn a known incompatible service into AWS by renaming the profile.
func storageConditionEndpointFamily(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	for _, item := range []struct{ domain, family string }{
		{"r2.cloudflarestorage.com", "r2"},
		{"myqcloud.com", "cos"}, {"tencentcos.cn", "cos"}, {"tencentcos.com", "cos"},
		{"aliyuncs.com", "oss"}, {"aliyuncs.com.cn", "oss"},
		{"qiniucs.com", "qiniu"}, {"qiniudn.com", "qiniu"},
	} {
		if host == item.domain || strings.HasSuffix(host, "."+item.domain) {
			return item.family
		}
	}
	if awsS3ConditionHost.MatchString(host) {
		return "aws"
	}
	return ""
}

func standardConditionEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	return err == nil && u.Scheme == "https" && u.User == nil &&
		(u.Port() == "" || u.Port() == "443") && (u.Path == "" || u.Path == "/") &&
		u.RawQuery == "" && u.Fragment == ""
}

// The returned mode is either standard S3 conditional PUT, COS's native
// forbid-overwrite header, or unsupported. DELETE is a separate capability.
func s3FileConditionMode(p Profile) (mode string, canDelete bool) {
	family := storageConditionEndpointFamily(p.Endpoint)
	provider := p.Provider
	if provider != "s3" && provider != "s3-compatible" && provider != "r2" && provider != "cos" {
		return "", false
	}
	if family == "oss" || family == "qiniu" {
		return "", false
	}
	if provider == "r2" || provider == "cos" {
		if family != "" && family != provider {
			return "", false
		}
		family = provider
	}
	switch family {
	case "cos":
		// This declaration also requires versioning to remain disabled for the
		// upload. A preflight alone cannot prevent concurrent bucket reconfiguration.
		if p.FileConditions == "create" {
			return "cos", false
		}
		return "", false
	case "r2":
		if storageConditionEndpointFamily(p.Endpoint) == "r2" && standardConditionEndpoint(p.Endpoint) || p.FileConditions == "create" {
			return "s3", false
		}
		return "", false
	case "aws":
		if standardConditionEndpoint(p.Endpoint) {
			return "s3", true
		}
	}
	if p.FileConditions == "create" || p.FileConditions == "create-delete" {
		return "s3", p.FileConditions == "create-delete"
	}
	return "", false
}

func (b *s3Backend) CheckFileCreate(ctx context.Context) error {
	if err := checkFileAccess(ctx); err != nil {
		return err
	}
	mode, _ := s3FileConditionMode(b.profile)
	switch mode {
	case "s3":
		return nil
	case "cos":
		return b.checkCOSFileVersioning(ctx)
	default:
		family := storageConditionEndpointFamily(b.profile.Endpoint)
		if family == "cos" || b.profile.Provider == "cos" {
			return &OperationError{"COS 禁止覆盖上传须明确声明条件创建，并保证上传期间桶版本控制持续关闭"}
		}
		if family == "oss" || family == "qiniu" || b.profile.Provider == "qiniu" {
			return &OperationError{"此服务未确认支持 S3 条件创建；请使用对应存储适配器或其他已支持的连接"}
		}
		return &OperationError{"此连接尚未声明条件创建契约；请确认服务支持后配置条件操作能力"}
	}
}

func (b *s3Backend) CheckFileMove(ctx context.Context) error {
	if err := checkFileAccess(ctx); err != nil {
		return err
	}
	_, allowed := s3FileConditionMode(b.profile)
	if !allowed {
		return &OperationError{"此连接未确认支持按来源 ETag 条件删除，无法安全移动；仍可复制到支持禁止覆盖的目标"}
	}
	return nil
}

func s3ConditionAttempt(options *s3.Options) {
	options.RetryMaxAttempts = 1
	options.Retryer = aws.NopRetryer{}
}

func (b *s3Backend) PutIfAbsent(ctx context.Context, key string, body io.ReadSeeker, info ObjectInfo) error {
	if err := validateStorageUpload(key, body, info); err != nil {
		return err
	}
	requestCtx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	if err := b.CheckFileCreate(ctx); err != nil {
		return err
	}
	input := &s3.PutObjectInput{
		Bucket: aws.String(b.bucket), Key: aws.String(key), Body: body,
		ContentLength: aws.Int64(info.Size), ContentType: aws.String(info.ContentType),
		Metadata: storageMetadata(info),
	}
	options := []func(*s3.Options){s3ConditionAttempt}
	mode, _ := s3FileConditionMode(b.profile)
	if mode == "cos" {
		options = append(options, s3.WithAPIOptions(smithyhttp.SetHeaderValue("x-cos-forbid-overwrite", "true")))
	} else {
		input.IfNoneMatch = aws.String("*")
	}
	// Version-state requests and reader validation can run user callbacks. Check
	// the original caller once more at the actual mutation boundary.
	if err := checkFileAccess(ctx); err != nil {
		return err
	}
	_, err := b.client.PutObject(requestCtx, input, options...)
	return sdkConditionError(requestCtx, "条件上传", err, ErrTargetExists)
}

func (b *s3Backend) DeleteIfMatch(ctx context.Context, key string, info ObjectInfo) error {
	if err := validateStorageKey(key); err != nil {
		return err
	}
	if !validStrongETag(info.ETag) {
		return &OperationError{"来源未提供有效的强 ETag，已停止删除"}
	}
	requestCtx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	if err := b.CheckFileMove(ctx); err != nil {
		return err
	}
	if err := checkFileAccess(ctx); err != nil {
		return err
	}
	_, err := b.client.DeleteObject(requestCtx, &s3.DeleteObjectInput{
		Bucket: aws.String(b.bucket), Key: aws.String(key), IfMatch: aws.String(info.ETag),
	}, s3ConditionAttempt)
	err = sdkConditionError(requestCtx, "条件删除", err, ErrSourceChanged)
	if errors.Is(err, ErrNotFound) {
		return ErrSourceChanged
	}
	return err
}

func (b *s3Backend) checkCOSFileVersioning(ctx context.Context) error {
	requestCtx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	result, err := b.client.GetBucketVersioning(requestCtx, &s3.GetBucketVersioningInput{Bucket: aws.String(b.bucket)},
		s3ConditionAttempt, func(options *s3.Options) {
			options.HTTPClient = bucketVersioningHTTPClient{client: b.httpClient}
		})
	if accessErr := checkFileAccess(ctx); accessErr != nil {
		return accessErr
	}
	if err := requestCtx.Err(); err != nil {
		return err
	}
	if err != nil {
		return &OperationError{"无法确认 COS 桶版本控制状态；请核对读取版本配置的权限与服务响应"}
	}
	if result.Status != "" {
		return &OperationError{"COS 桶已启用或暂停版本控制，不能保证禁止覆盖上传；请使用从未启用版本控制的桶"}
	}
	return nil
}

func sdkConditionError(ctx context.Context, operation string, err, conflict error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	status := 0
	var awsStatus interface{ HTTPStatusCode() int }
	var ossStatus interface{ HttpStatusCode() int }
	if errors.As(err, &awsStatus) {
		status = awsStatus.HTTPStatusCode()
	} else if errors.As(err, &ossStatus) {
		status = ossStatus.HttpStatusCode()
	}
	if status == http.StatusConflict || status == http.StatusPreconditionFailed {
		return conflict
	}
	return safeStorageError(operation, err)
}

// Both SDKs decode absent Status as unversioned. Reject unrelated, truncated or
// duplicate-status XML before that interpretation can authorize an upload.
type bucketVersioningHTTPClient struct {
	client interface {
		Do(*http.Request) (*http.Response, error)
	}
}

func (c bucketVersioningHTTPClient) Do(request *http.Request) (*http.Response, error) {
	response, err := c.client.Do(request)
	if err != nil {
		return response, err
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		return nil, errors.New("桶版本控制查询失败")
	}
	const limit = 64 << 10
	data, readErr := io.ReadAll(io.LimitReader(response.Body, limit+1))
	_ = response.Body.Close()
	var document struct {
		XMLName xml.Name `xml:"VersioningConfiguration"`
		Status  []string `xml:"Status"`
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	if readErr != nil || len(data) > limit || decoder.Decode(&document) != nil || len(document.Status) > 1 ||
		len(document.Status) == 1 && strings.TrimSpace(document.Status[0]) == "" {
		return nil, errors.New("桶版本控制响应无效")
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errors.New("桶版本控制响应无效")
		}
		switch token := token.(type) {
		case xml.CharData:
			if len(bytes.TrimSpace(token)) != 0 {
				return nil, errors.New("桶版本控制响应无效")
			}
		case xml.Comment:
		default:
			return nil, errors.New("桶版本控制响应无效")
		}
	}
	response.Body = io.NopCloser(bytes.NewReader(data))
	return response, nil
}
