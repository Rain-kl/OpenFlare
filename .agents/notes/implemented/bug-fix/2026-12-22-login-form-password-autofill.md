# Agent Note: 登录与注册表单浏览器密码保存修复

Status: implemented

## Problem

实际使用中发现，登录页输入账号密码并成功登录后，浏览器不弹出保存密码提示，之后也不能自动填充。检查 `frontend/components/auth/login-form.tsx` 后确认，用户名与密码输入框已设置 `autoComplete='username'` / `'current-password'`，但表单区域是普通 `div`，输入框没有 `name` 属性，提交靠按钮点击与输入框的 Enter `onKeyDown` 触发 JS 逻辑。浏览器密码管理器主要依据原生表单提交识别登录表单，缺少 `<form>` 时通常不会触发保存提示。

全仓排查同类账号密码表单：`register-form.tsx` 存在同样问题（`new-password` 已设置，但无 `<form>`、无 `name`）；`otp-form.tsx` 是邮箱验证码输入，不涉及密码保存，不做修改；其余密码类输入为后台配置密钥或已位于原生表单内的改密表单，不在本修复范围。

## Decision

登录与注册表单做最小语义修复：

1. 表单区域由 `div` 改为 `<form>`，`onSubmit` 中 `preventDefault` 后调用原有登录/注册逻辑，样式类名保持不变。
2. 主提交按钮改为 `type='submit'` 并移除原 `onClick`；显示/隐藏密码、获取验证码、OAuth 等按钮保持 `type='button'`，Cap 验证组件内部按钮亦为 `type='button'`，不受影响。
3. 各输入框补充 `name` 属性（`username`、`password`、`nickname`、`email`、`code`），与已有 `autoComplete` 配合供密码管理器识别。
4. 移除各输入框重复的 Enter `onKeyDown` 处理，回车提交由原生表单提交统一覆盖，行为不变。

## Alternatives considered

### 仅补充 `name` 属性

浏览器保存密码的触发点主要是表单提交事件，仅加 `name` 而不引入 `<form>` 仍可能不弹保存提示，不能解决根因。

### 使用 Credential Management API 主动保存

需要额外 JS 逻辑与浏览器兼容处理，复杂度明显高于原生表单语义，且与现有登录流程耦合，不采用。

## Consequences

- 登录、注册成功后浏览器可正常识别表单并提示保存密码，后续可自动填充。
- 校验、Cap 验证、OAuth、错误提示与跳转逻辑均未改变；回车与点击提交行为与修复前一致。
- 参与模型与分工：由 Muse Spark 负责问题定位、代码修改与验证；需求与验收由项目使用者提出。
