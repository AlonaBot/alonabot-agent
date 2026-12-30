// Package personas 保存人格及其 Profile 引用，维护已发布基础人格快照。
//
// # 包的组成
//
// [Store] 拥有人格快照锁；[Persona] 保存完整提示词；[SelectProfile] 分配或查询会话配置。
// [Selections] 校验人格和聊天模型引用，通过 Core 更新有效配置。
package personas
