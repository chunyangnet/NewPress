package objectstorage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"path"
)

func (b *webDAVBackend) CheckFileCreate(ctx context.Context) error {
	if err := checkFileAccess(ctx); err != nil {
		return err
	}
	if b.profile.Provider != "cloudreve" && (b.profile.Provider != "webdav" ||
		b.profile.FileConditions != "create" && b.profile.FileConditions != "create-delete") {
		return &OperationError{"此 WebDAV 尚未确认执行禁止覆盖条件；请确认服务契约后配置文件并发保护"}
	}
	return nil
}

func (b *webDAVBackend) CheckFileMove(ctx context.Context) error {
	if err := checkFileAccess(ctx); err != nil {
		return err
	}
	// Cloudreve 3 ignores If-Match and lock checks; Cloudreve 4 needs a separate
	// locked-source adapter. Generic DAV requires an explicit server contract.
	if b.profile.Provider != "webdav" || b.profile.FileConditions != "create-delete" {
		return &OperationError{"来源 WebDAV 尚未确认变更保护，无法安全移动；可以选择复制"}
	}
	return nil
}

func (b *webDAVBackend) PutIfAbsent(ctx context.Context, key string, body io.ReadSeeker, info ObjectInfo) error {
	if err := validateStorageUpload(key, body, info); err != nil {
		return err
	}
	if err := b.CheckFileCreate(ctx); err != nil {
		return err
	}
	// Cloudreve ignores PUT If-None-Match. Publish a random ordinary file from
	// the same directory using MOVE Overwrite:F; its rename cannot replace the
	// final name. Keep the extension for providers that restrict upload types.
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return &OperationError{"无法生成文件传输标识"}
	}
	ext := path.Ext(key)
	if len(ext) > 32 {
		ext = ""
	}
	temporary := path.Join(path.Dir(key), "newpress-upload-"+hex.EncodeToString(nonce[:])+ext)
	if err := validateStorageKey(temporary); err != nil {
		return &OperationError{"目标路径过长，无法创建传输临时文件"}
	}
	if _, err := b.Head(ctx, temporary); err == nil {
		return &OperationError{"临时文件名冲突，请重试"}
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	if err := b.ensureDirectories(ctx, temporary); err != nil {
		return err
	}
	if err := checkFileAccess(ctx); err != nil {
		return err
	}
	fail := func(err error) error {
		// An ambiguous response does not establish ownership of a remaining
		// path. Never delete the destination or a possibly replaced temporary
		// path as compensation, and never bypass revocation to clean up.
		return fileResultError(ctx, &stagedFileError{key: temporary, cause: err})
	}
	if err := b.Put(ctx, temporary, body, info); err != nil {
		return fail(err)
	}
	if err := checkFileAccess(ctx); err != nil {
		return fail(err)
	}
	if err := verifyRemote(ctx, b, Record{RemoteKey: temporary, Size: info.Size, SHA256: info.SHA256}, true); err != nil {
		return fail(err)
	}
	if err := checkFileAccess(ctx); err != nil {
		return fail(err)
	}
	sourceURL, err := b.objectURL(temporary)
	if err != nil {
		return fail(err)
	}
	targetURL, err := b.objectURL(key)
	if err != nil {
		return fail(err)
	}
	req, err := b.request(ctx, "MOVE", sourceURL, nil)
	if err != nil {
		return fail(err)
	}
	req.Header.Set("Destination", targetURL.String())
	req.Header.Set("Overwrite", "F")
	resp, err := b.client.Do(req)
	if err != nil {
		return fail(davRequestError(ctx, err))
	}
	status := resp.StatusCode
	closeDAVResponse(resp)
	if status == http.StatusCreated {
		if err := checkFileAccess(ctx); err != nil {
			return fail(err)
		}
		return nil
	}
	if status == http.StatusPreconditionFailed {
		return fail(ErrTargetExists)
	}
	// 204 normally means replacement; 207 can contain partial failures. Neither
	// is accepted as proof of successful non-overwriting creation.
	return fail(davStatusError(status))
}

func (b *webDAVBackend) OpenForMove(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error) {
	if err := b.CheckFileMove(ctx); err != nil {
		return nil, ObjectInfo{}, err
	}
	expected, err := b.Head(ctx, key) // Reject collections before the GET.
	if err != nil {
		return nil, ObjectInfo{}, err
	}
	if !validStrongETag(expected.ETag) {
		return nil, ObjectInfo{}, &OperationError{"来源未提供可靠的内容标识，无法安全移动；可以选择复制"}
	}
	if err := checkFileAccess(ctx); err != nil {
		return nil, ObjectInfo{}, err
	}
	reader, info, err := b.Open(ctx, key)
	if err != nil {
		return nil, info, err
	}
	if info.ETag != expected.ETag {
		reader.Close()
		return nil, ObjectInfo{}, &OperationError{"来源内容或下载地址已变化，无法确认移动条件；可以选择复制"}
	}
	return reader, info, nil
}

func (b *webDAVBackend) DeleteIfMatch(ctx context.Context, key string, info ObjectInfo) error {
	if err := b.CheckFileMove(ctx); err != nil {
		return err
	}
	if !validStrongETag(info.ETag) {
		return &OperationError{"来源未提供可靠的内容标识，已停止删除"}
	}
	u, err := b.objectURL(key)
	if err != nil {
		return err
	}
	req, err := b.request(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("If-Match", info.ETag)
	resp, err := b.client.Do(req)
	if err != nil {
		return davRequestError(ctx, err)
	}
	defer closeDAVResponse(resp)
	if resp.StatusCode == http.StatusPreconditionFailed || resp.StatusCode == http.StatusConflict || resp.StatusCode == http.StatusNotFound {
		return ErrSourceChanged
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return davStatusError(resp.StatusCode)
}
