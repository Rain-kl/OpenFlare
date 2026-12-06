// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package cap

import (
	"context"

	pkgcap "github.com/Rain-kl/OpenFlare/pkg/cap"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const defaultCapScope = "login"

// ChallengeResponse is a local type alias for the pkg/cap.ChallengeResponse struct
type ChallengeResponse = pkgcap.ChallengeResponse

type challengeRequest struct {
	Scope string `json:"scope" form:"scope"`
}

type redeemRequest struct {
	Token     string `json:"token" binding:"required"`
	Solutions []int  `json:"solutions" binding:"required"`
	Scope     string `json:"scope" form:"scope"`
}

func normalizeCapScope(scope string) string {
	if scope == "" {
		return defaultCapScope
	}
	return scope
}

func generateChallenge(ctx context.Context, req challengeRequest) (*ChallengeResponse, error) {
	mgr := GetDefaultManager()
	if mgr == nil {
		logger.WarnF(ctx, "[Cap] Challenge rejected: CAPTCHA manager is not configured")
		return nil, internalError(errCapNotConfigured)
	}

	resp, err := mgr.Generate(ctx, normalizeCapScope(req.Scope))
	if err != nil {
		logger.ErrorF(ctx, "[Cap] Failed to generate challenge: %v", err)
		return nil, internalError(errCapChallengeFailed)
	}
	return resp, nil
}

func redeemChallenge(ctx context.Context, req redeemRequest) (*RedeemResponse, error) {
	mgr := GetDefaultManager()
	if mgr == nil {
		logger.WarnF(ctx, "[Cap] Redeem rejected: CAPTCHA manager is not configured")
		return nil, internalError(errCapNotConfigured)
	}

	resp, err := mgr.Redeem(ctx, req.Token, req.Solutions, normalizeCapScope(req.Scope))
	if err != nil {
		logger.ErrorF(ctx, "[Cap] Failed to redeem challenge: %v", err)
		return nil, internalError(errCapRedeemFailed)
	}
	if !resp.Success {
		msg := resp.Error
		if msg == "" {
			msg = errCapRedeemFailed
		}
		return nil, badRequestError(msg)
	}
	return resp, nil
}
