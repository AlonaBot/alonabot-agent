// Package runtime 编排交互对话、定时任务、插件轮次和独立 Run。
//
// # 包的组成
//
// [Engine] 负责各入口的准备、执行与收尾，以及命令、上下文和模型服务的准入、选型与媒体授权。
// dispatch 按发起人和历史键排队，turn 管理轮次生命周期。
// [Engine] 按配置为需要确认的工具选择审批模型，toolloop 推进模型与工具调用，generation 处理普通和流式生成。
package runtime
