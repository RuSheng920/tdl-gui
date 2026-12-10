package gui

// 消息媒体类型（msgItem.Kind 的取值）。
//
// 这是前端渲染分支的依据，也是 /api/messages 契约的一部分：
// 前端按 kind 决定画图/画播放器/画文件行，改字面量等于改协议。
const (
	kindText     = "text"
	kindPhoto    = "photo"
	kindVideo    = "video"
	kindAudio    = "audio"
	kindDocument = "document"
)
