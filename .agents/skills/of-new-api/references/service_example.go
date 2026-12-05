// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Apache-2.0

package references

import (
	"context"
	"errors"
	"fmt"

	"github.com/Rain-kl/OpenFlare/pkg/logger"
	"go.uber.org/zap"
)

// CustomService 示例业务编排结构体（当确需注入外部客户端等状态时使用）
type CustomService struct {
	// 仅注入外部客户端或抽象依赖；严禁跨模块持有或暴露 *gorm.DB。
}

// NewCustomService 创建 CustomService 实例的构造函数
func NewCustomService() *CustomService {
	return &CustomService{}
}

// ProcessBusinessData 演示核心业务处理逻辑的 Service 方法
// 1. 首位参数必须是 context.Context，以传播链路追踪 (OTel) 和超时控制。
// 2. 方法签名应该只包含纯 Go 的参数与返回值，禁止导入 Gin 或与 HTTP 相关的协议依赖。
// 3. 将可能发生的核心异常通过 error 返回给上层，而不是在这一层转换成 HTTP 状态码。
func (s *CustomService) ProcessBusinessData(ctx context.Context, userID int64, payload string) (string, error) {
	if payload == "" {
		return "", errors.New("payload cannot be empty")
	}

	// 模拟执行业务逻辑...
	logger.Info(ctx, "processing custom business data in service",
		zap.Int64("user_id", userID),
		zap.String("payload", payload),
	)

	// 持久化操作请下沉到所属模块的 internal/store 或控制面用例，跨模块事务通过 db.WithinTx(ctx, fn) 传播。
	result := fmt.Sprintf("Success processed data for user %d: %s", userID, payload)

	return result, nil
}
