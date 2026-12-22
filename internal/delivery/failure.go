package delivery

import (
	"context"
	"errors"
)

// Failure identifies a safe category for an error returned by the sender.
// The queue stores only the recognized category and displays a fixed message.
type Failure string

const (
	ErrCardAlreadyExists Failure = "card_already_exists"
	ErrOutcomeUnknown    Failure = "outcome_unknown"
	ErrTokenFailed       Failure = "token_failed"
	ErrCardMissing       Failure = "card_missing"
	ErrTargetChanged     Failure = "target_changed"
	failureOther         Failure = "other"
)

func (f Failure) Error() string {
	switch f {
	case ErrCardAlreadyExists:
		return "卡片已存在，无法确认本次创建结果"
	case ErrOutcomeUnknown:
		return "投递结果不明"
	case ErrTokenFailed:
		return "获取钉钉访问令牌失败"
	case ErrCardMissing:
		return "要更新的卡片不存在"
	case ErrTargetChanged:
		return "通知目标配置已变更"
	default:
		return "钉钉卡片投递失败"
	}
}

func classifyFailure(err error) Failure {
	if err == nil {
		return ""
	}
	for _, failure := range []Failure{ErrCardAlreadyExists, ErrOutcomeUnknown, ErrTokenFailed, ErrCardMissing, ErrTargetChanged} {
		if errors.Is(err, failure) {
			return failure
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return ErrOutcomeUnknown
	}
	return failureOther
}

func (f Failure) requiresManualRetry() bool {
	return f == ErrCardAlreadyExists || f == ErrCardMissing || f == ErrTargetChanged
}
