package objectstorage

import (
	"context"
	"errors"
	"io"
)

// The ordinary Backend methods also serve managed media synchronization. Only
// manual file transfers require these atomic conditional operations.
type fileCreator interface {
	CheckFileCreate(context.Context) error
	PutIfAbsent(context.Context, string, io.ReadSeeker, ObjectInfo) error
}

type fileMover interface {
	CheckFileMove(context.Context) error
	DeleteIfMatch(context.Context, string, ObjectInfo) error
}

type fileMoveOpener interface {
	OpenForMove(context.Context, string) (io.ReadCloser, ObjectInfo, error)
}

func protectedCreator(ctx context.Context, b Backend) (fileCreator, error) {
	creator, ok := b.(fileCreator)
	if !ok {
		return nil, &OperationError{"此存储尚未提供禁止覆盖保护，无法上传或复制到新路径"}
	}
	if err := creator.CheckFileCreate(ctx); err != nil {
		return nil, err
	}
	return creator, nil
}

// RFC 9110 entity-tag syntax. A weak validator or wildcard cannot identify the
// bytes that were read, and untrusted values must not become header syntax.
func validStrongETag(value string) bool {
	if len(value) < 2 || len(value) > 1024 || value[0] != '"' || value[len(value)-1] != '"' {
		return false
	}
	for i := 1; i < len(value)-1; i++ {
		if value[i] < 0x21 || value[i] == '"' || value[i] == 0x7f {
			return false
		}
	}
	return true
}

// A copy exists when this is returned. Never roll it back by an unconditional
// delete, and never report the requested move as a successful copy.
type MoveIncompleteError struct{ cause error }

func (e *MoveIncompleteError) Error() string {
	if errors.Is(e.cause, ErrSourceChanged) {
		return "目标已复制；来源已变化，已停止删除，移动未完成，请刷新后核对"
	}
	return "目标已复制；来源删除结果未确认，移动未完成，请刷新后核对"
}

func (e *MoveIncompleteError) Unwrap() error { return e.cause }

type stagedFileError struct {
	key   string
	cause error
}

func (e *stagedFileError) Error() string {
	message := "文件发布结果未确认"
	if errors.Is(e.cause, ErrTargetExists) {
		message = ErrTargetExists.Error()
	}
	if e.key == "" {
		return message + "，请刷新后核对目标目录"
	}
	return message + "；目标目录可能留有本次临时文件 " + e.key + "，请核对后清理"
}

func (e *stagedFileError) Unwrap() error { return e.cause }

// Revocation must win over remote errors. A deadline cannot undo a committed
// remote write, so retain its incomplete phase without disclosing a temporary
// path when the original caller can no longer be checked in this context.
func fileResultError(ctx context.Context, err error) error {
	if accessErr := checkFileAccess(ctx); accessErr != nil {
		if errors.Is(accessErr, context.DeadlineExceeded) {
			var move *MoveIncompleteError
			if errors.As(err, &move) {
				return &MoveIncompleteError{cause: accessErr}
			}
			var staged *stagedFileError
			if errors.As(err, &staged) {
				return &stagedFileError{cause: accessErr}
			}
		}
		return accessErr
	}
	return err
}
