// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package node

import (
	"context"
	"errors"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Rain-kl/OpenFlare/internal/apps/oauth"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/identity"
	cpnode "github.com/Rain-kl/OpenFlare/internal/controlplane/node"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/shared/httpx"
	"github.com/Rain-kl/OpenFlare/internal/shared/response"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

const (
	errTagIDInvalid        = "invalid tag ID"
	errTagNameRequired     = "tag name is required and must not exceed 64 characters"
	errTagSlugInvalid      = "tag slug must contain only lowercase letters, digits, and hyphens"
	errTagColorInvalid     = "tag color is not allowed"
	errTagWeightInvalid    = "tag weight must be between 0.01 and 100"
	errTagNotFound         = "node tag not found"
	errTagSlugConflict     = "tag slug already exists"
	errTagKindInvalid      = "node tag type must be ordinary or region"
	errTagKindImmutable    = "node tag type cannot be changed"
	errNodeCapacityInvalid = "node capacity values must be non-negative"
	errListNodeTagsFailed  = "failed to list node tags"
	errCreateNodeTagFailed = "failed to create node tag"
	errUpdateNodeTagFailed = "failed to update node tag"
	errDeleteNodeTagFailed = "failed to delete node tag"
	defaultTagColor        = "blue"
	defaultTagWeight       = 1.0
	defaultNodeCapacityWt  = 100
	minTagWeight           = 0.01
	maxTagWeight           = 100.0
	maxTagNameLength       = 64
	maxTagDescLength       = 255
)

type tagLogicError struct {
	status int
	msg    string
}

func (e *tagLogicError) Error() string {
	return e.msg
}

// StatusCode returns the HTTP status code associated with this error.
func (e *tagLogicError) StatusCode() int { return e.status }

func newTagLogicError(status int, msg string) error {
	return &tagLogicError{status: status, msg: msg}
}

var (
	tagSlugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,62}[a-z0-9])?$`)
	allowedTagCols = map[string]struct{}{
		"slate": {}, "gray": {}, "zinc": {}, "neutral": {}, "stone": {},
		"red": {}, "orange": {}, "amber": {}, "yellow": {}, "lime": {},
		"green": {}, "emerald": {}, "teal": {}, "cyan": {}, "sky": {},
		"blue": {}, "indigo": {}, "violet": {}, "purple": {}, "fuchsia": {},
		"pink": {}, "rose": {},
	}
)

// TagBindingInput specifies a tag slug and optional node-level weight override attached to a node.
type TagBindingInput struct {
	TagID          uint     `json:"tag_id,omitempty"`
	Slug           string   `json:"slug,omitempty"`
	WeightOverride *float64 `json:"weight_override,omitempty"`
}

// TagInput is the create/update payload for node routing tags.
type TagInput struct {
	Kind          string   `json:"kind,omitempty"`
	Name          string   `json:"name"`
	Slug          string   `json:"slug"`
	Color         string   `json:"color"`
	Description   string   `json:"description"`
	DefaultWeight *float64 `json:"default_weight"`
}

// TagView is the API representation of an OpenFlareNodeTag.
type TagView struct {
	ID            uint      `json:"id"`
	Kind          string    `json:"kind"`
	Name          string    `json:"name"`
	Slug          string    `json:"slug"`
	Color         string    `json:"color"`
	Description   string    `json:"description"`
	DefaultWeight float64   `json:"default_weight"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func toTagView(tag *cpnode.OpenFlareNodeTag) *TagView {
	if tag == nil {
		return nil
	}
	return &TagView{
		ID:            tag.ID,
		Kind:          tag.Kind,
		Name:          tag.Name,
		Slug:          tag.Slug,
		Color:         tag.Color,
		Description:   tag.Description,
		DefaultWeight: tag.DefaultWeight,
		CreatedAt:     tag.CreatedAt,
		UpdatedAt:     tag.UpdatedAt,
	}
}

func validateWeight(w float64) error {
	if math.IsNaN(w) || math.IsInf(w, 0) || w < minTagWeight || w > maxTagWeight {
		return newTagLogicError(http.StatusBadRequest, errTagWeightInvalid)
	}
	return nil
}

func normalizeAndValidateTagInput(input TagInput) (name, slug, color, desc string, weight float64, err error) {
	name = strings.TrimSpace(input.Name)
	if name == "" || len([]rune(name)) > maxTagNameLength {
		return "", "", "", "", 0, newTagLogicError(http.StatusBadRequest, errTagNameRequired)
	}
	slug = strings.ToLower(strings.TrimSpace(input.Slug))
	if !tagSlugPattern.MatchString(slug) {
		return "", "", "", "", 0, newTagLogicError(http.StatusBadRequest, errTagSlugInvalid)
	}
	color = strings.ToLower(strings.TrimSpace(input.Color))
	if color == "" {
		color = defaultTagColor
	}
	if _, ok := allowedTagCols[color]; !ok {
		return "", "", "", "", 0, newTagLogicError(http.StatusBadRequest, errTagColorInvalid)
	}
	desc = strings.TrimSpace(input.Description)
	if len([]rune(desc)) > maxTagDescLength {
		desc = string([]rune(desc)[:maxTagDescLength])
	}
	weight = defaultTagWeight
	if input.DefaultWeight != nil {
		weight = *input.DefaultWeight
	}
	if err := validateWeight(weight); err != nil {
		return "", "", "", "", 0, err
	}
	return name, slug, color, desc, weight, nil
}

func validateNodeCapacityAndTags(input Input) ([]cpnode.TagBindingSpec, error) {
	if input.CapacityBandwidthMbps < 0 || input.CapacityConnections < 0 || input.CapacityWeight < 0 {
		return nil, newTagLogicError(http.StatusBadRequest, errNodeCapacityInvalid)
	}
	if input.Tags == nil {
		return nil, nil
	}
	specs := make([]cpnode.TagBindingSpec, 0, len(input.Tags))
	for _, item := range input.Tags {
		slug := strings.ToLower(strings.TrimSpace(item.Slug))
		if item.TagID == 0 && !tagSlugPattern.MatchString(slug) {
			return nil, newTagLogicError(http.StatusBadRequest, errTagSlugInvalid)
		}
		if item.WeightOverride != nil {
			if err := validateWeight(*item.WeightOverride); err != nil {
				return nil, err
			}
		}
		specs = append(specs, cpnode.TagBindingSpec{
			TagID:          item.TagID,
			Slug:           slug,
			WeightOverride: item.WeightOverride,
		})
	}
	return specs, nil
}

func nodeTagBindingError(err error) error {
	if errors.Is(err, cpnode.ErrUnknownNodeTag) || errors.Is(err, cpnode.ErrMultipleNodeRegions) {
		return newTagLogicError(http.StatusBadRequest, err.Error())
	}
	return err
}

func normalizeNodeCapacityWeight(w int) int {
	if w <= 0 {
		return defaultNodeCapacityWt
	}
	return w
}

func attachNodeTagsToViews(ctx context.Context, views []*View) {
	if len(views) == 0 {
		return
	}
	nodeIDs := make([]string, 0, len(views))
	for _, view := range views {
		if view != nil && view.NodeID != "" {
			nodeIDs = append(nodeIDs, view.NodeID)
		}
	}
	if len(nodeIDs) == 0 {
		return
	}
	byNode, err := cpnode.ListTagSummariesByNodeIDs(ctx, nodeIDs)
	if err != nil {
		logger.WarnF(ctx, "failed to load node tag summaries: %v", err)
		return
	}
	for _, view := range views {
		if view == nil {
			continue
		}
		if tags := byNode[view.NodeID]; len(tags) > 0 {
			view.Tags = tags
		} else {
			view.Tags = []cpnode.TagSummary{}
		}
	}
}

// ListTags returns all configured node routing tags.
func ListTags(ctx context.Context, ownerID uint64, kind string) ([]TagView, error) {
	if kind != "" && kind != cpnode.NodeTagOrdinary && kind != cpnode.NodeTagRegion {
		return nil, newTagLogicError(http.StatusBadRequest, errTagKindInvalid)
	}
	rows, err := cpnode.ListTags(ctx, ownerID, kind)
	if err != nil {
		return nil, err
	}
	views := make([]TagView, 0, len(rows))
	for i := range rows {
		views = append(views, *toTagView(&rows[i]))
	}
	return views, nil
}

// CreateTag validates and creates a new node routing tag.
func CreateTag(ctx context.Context, ownerID uint64, input TagInput) (*TagView, error) {
	name, slug, color, desc, weight, err := normalizeAndValidateTagInput(input)
	if err != nil {
		return nil, err
	}
	if input.Kind == "" {
		input.Kind = cpnode.NodeTagOrdinary
	}
	switch input.Kind {
	case cpnode.NodeTagRegion:
		weight = defaultTagWeight
	case cpnode.NodeTagOrdinary:
	default:
		return nil, newTagLogicError(http.StatusBadRequest, errTagKindInvalid)
	}
	item := &cpnode.OpenFlareNodeTag{
		OwnerUserID:   ownerID,
		Kind:          input.Kind,
		Name:          name,
		Slug:          slug,
		Color:         color,
		Description:   desc,
		DefaultWeight: weight,
	}
	if err := cpnode.CreateTag(ctx, item); err != nil {
		if db.IsUniqueConstraintError(err) {
			return nil, newTagLogicError(http.StatusConflict, errTagSlugConflict)
		}
		return nil, err
	}
	return toTagView(item), nil
}

// UpdateTag validates and updates an existing node routing tag.
func UpdateTag(ctx context.Context, ownerID uint64, id uint, input TagInput) (*TagView, error) {
	item, err := cpnode.GetTagByID(ctx, ownerID, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newTagLogicError(http.StatusNotFound, errTagNotFound)
		}
		return nil, err
	}
	name, slug, color, desc, weight, err := normalizeAndValidateTagInput(input)
	if err != nil {
		return nil, err
	}
	if input.Kind != "" && input.Kind != item.Kind {
		return nil, newTagLogicError(http.StatusBadRequest, errTagKindImmutable)
	}
	if item.Kind == cpnode.NodeTagRegion {
		weight = defaultTagWeight
	}
	item.Name = name
	item.Slug = slug
	item.Color = color
	item.Description = desc
	item.DefaultWeight = weight
	if err := cpnode.SaveTag(ctx, item); err != nil {
		if db.IsUniqueConstraintError(err) {
			return nil, newTagLogicError(http.StatusConflict, errTagSlugConflict)
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newTagLogicError(http.StatusNotFound, errTagNotFound)
		}
		return nil, err
	}
	return toTagView(item), nil
}

// DeleteTag removes a node routing tag and its node bindings.
func DeleteTag(ctx context.Context, ownerID uint64, id uint) error {
	if err := cpnode.DeleteTag(ctx, ownerID, id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return newTagLogicError(http.StatusNotFound, errTagNotFound)
		}
		if errors.Is(err, cpnode.ErrNodeRegionInUse) {
			return newTagLogicError(http.StatusConflict, "nodeRegionInUse")
		}
		return err
	}
	return nil
}

func abortTagLogicError(c *gin.Context, err error, internalMsg string) {
	ctx := c.Request.Context()
	var logicErr *tagLogicError
	if errors.As(err, &logicErr) {
		switch logicErr.status {
		case http.StatusBadRequest:
			response.AbortBadRequest(c, logicErr.msg)
		case http.StatusNotFound:
			response.AbortNotFound(c, logicErr.msg)
		case http.StatusConflict:
			response.AbortConflict(c, logicErr.msg)
		default:
			response.AbortInternal(c, logicErr.msg)
		}
		return
	}
	logger.ErrorF(ctx, "%s: %v", internalMsg, err)
	response.AbortInternal(c, internalMsg)
}

// ListNodeTagsHandler 获取节点路由标签列表
// @Summary 获取节点路由标签列表
// @Description 获取所有节点路由分类标签与默认权重，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param kind query string false "标签类型" Enums(ordinary, region)
// @Param node_id query int false "查看指定节点所属用户的标签"
// @Success 200 {object} response.Any{data=[]node.TagView} "节点标签列表"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 500 {object} response.Any "服务器错误"
// @Router /api/v1/d/node-tags [get]
func ListNodeTagsHandler(c *gin.Context) {
	ctx := c.Request.Context()
	user, _ := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey)
	ownerID := user.ID
	if raw := c.Query("node_id"); raw != "" {
		id, err := strconv.ParseUint(raw, 10, strconv.IntSize)
		if err != nil || id == 0 {
			response.AbortBadRequest(c, errTagIDInvalid)
			return
		}
		node, err := cpnode.GetNodeByID(ctx, uint(id))
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.AbortNotFound(c, errNodeNotFound)
			return
		}
		if err != nil {
			abortTagLogicError(c, err, errListNodeTagsFailed)
			return
		}
		ownerID = node.OwnerUserID
	}
	views, err := ListTags(ctx, ownerID, c.Query("kind"))
	if err != nil {
		abortTagLogicError(c, err, errListNodeTagsFailed)
		return
	}
	c.JSON(http.StatusOK, response.OK(views))
}

// CreateNodeTagHandler 创建节点路由标签
// @Summary 创建节点路由标签
// @Description 创建节点路由标签并设置默认权重，需要管理员权限
// @Tags openflare-node
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param body body node.TagInput true "节点标签参数"
// @Success 200 {object} response.Any{data=node.TagView} "创建成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 409 {object} response.Any "标识符冲突"
// @Failure 500 {object} response.Any "服务器错误"
// @Router /api/v1/d/node-tags [post]
func CreateNodeTagHandler(c *gin.Context) {
	var input TagInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	user, _ := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey)
	view, err := CreateTag(c.Request.Context(), user.ID, input)
	if err != nil {
		abortTagLogicError(c, err, errCreateNodeTagFailed)
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// UpdateNodeTagHandler 更新节点路由标签
// @Summary 更新节点路由标签
// @Description 更新指定节点路由标签名称、标识符、颜色与默认权重，需要管理员权限
// @Tags openflare-node
// @Accept json
// @Produce json
// @Security SessionCookie
// @Param id path int true "标签 ID"
// @Param body body node.TagInput true "节点标签参数"
// @Success 200 {object} response.Any{data=node.TagView} "更新成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 409 {object} response.Any "标识符冲突"
// @Failure 500 {object} response.Any "服务器错误"
// @Router /api/v1/d/node-tags/{id}/update [post]
func UpdateNodeTagHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	var input TagInput
	if !httpx.BindJSON(c, &input) {
		return
	}
	user, _ := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey)
	view, err := UpdateTag(c.Request.Context(), user.ID, id, input)
	if err != nil {
		abortTagLogicError(c, err, errUpdateNodeTagFailed)
		return
	}
	c.JSON(http.StatusOK, response.OK(view))
}

// DeleteNodeTagHandler 删除节点路由标签
// @Summary 删除节点路由标签
// @Description 删除指定节点路由标签及其所有节点绑定，需要管理员权限
// @Tags openflare-node
// @Produce json
// @Security SessionCookie
// @Param id path int true "标签 ID"
// @Success 200 {object} response.Any{data=string} "删除成功"
// @Failure 400 {object} response.Any "参数错误"
// @Failure 401 {object} response.Any "未登录"
// @Failure 404 {object} response.Any "无权限或不存在"
// @Failure 500 {object} response.Any "服务器错误"
// @Router /api/v1/d/node-tags/{id}/delete [post]
func DeleteNodeTagHandler(c *gin.Context) {
	id, ok := httpx.IDParam(c)
	if !ok {
		return
	}
	user, _ := oauth.GetFromContext[*identity.User](c, oauth.UserObjKey)
	if err := DeleteTag(c.Request.Context(), user.ID, id); err != nil {
		abortTagLogicError(c, err, errDeleteNodeTagFailed)
		return
	}
	c.JSON(http.StatusOK, response.OKNil())
}
