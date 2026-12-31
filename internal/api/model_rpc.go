package api

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	embedapi "github.com/AlonaBot/AlonaBot/sdk/ai/embed"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/ai/rerank"
	"github.com/AlonaBot/AlonaBot/sdk/ai/speech"
	"github.com/AlonaBot/AlonaBot/sdk/permission/caller"
)

// Generation 提供普通生成和流式生成。
type Generation interface {
	Generate(*sdk.RPCContext, llm.Request) (llm.Response, error)
	GenerateStream(*sdk.RPCContext, llm.Request, func(llm.Delta) error) (llm.Response, error)
}

// ModelServices 提供各专用模型的调用入口。
type ModelServices interface {
	Embed(*sdk.RPCContext, embedapi.Request) (embedapi.Response, error)
	Transcribe(*sdk.RPCContext, speech.TranscribeRequest) (speech.TranscribeResponse, error)
	Synthesize(*sdk.RPCContext, speech.SynthesizeRequest) (speech.SynthesizeResponse, error)
	Rerank(*sdk.RPCContext, rerank.Request) (rerank.Response, error)
	Decide(*sdk.RPCContext, decide.ServiceRequest) (decide.Response, error)
}

// RegisterModels 绑定普通生成、流式生成和各专用模型服务。
func RegisterModels(p *sdk.Plugin, generate Generation, services ModelServices) {
	p.RPC(llm.GenerateService).Permission(caller.Any).Reentrant().Handle(generate.Generate)
	p.RPCStream(llm.GenerateStreamService).Permission(caller.Any).Reentrant().Handle(generate.GenerateStream)
	p.RPC(embedapi.Service).Permission(caller.Any).Reentrant().Handle(services.Embed)
	p.RPC(speech.TranscribeService).Permission(caller.Any).Reentrant().Handle(services.Transcribe)
	p.RPC(speech.SynthesizeService).Permission(caller.Any).Reentrant().Handle(services.Synthesize)
	p.RPC(rerank.Service).Permission(caller.Any).Reentrant().Handle(services.Rerank)
	p.RPC(decide.Service).Permission(caller.Any).Reentrant().Handle(services.Decide)
}
