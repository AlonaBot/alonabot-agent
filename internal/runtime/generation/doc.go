// Package generation 处理插件的普通和流式模型生成请求。
//
// # 包的组成
//
// [Service] 共用准入、请求准备、媒体转述和模型回退流程。
// [Service.Generate] 汇总正文，[Service.GenerateStream] 逐段发送并处理下游取消。
package generation
