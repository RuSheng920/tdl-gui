package gui

// 常用 MIME 常量。
//
// 为什么不用 mime.TypeByExtension：Windows 上它查注册表，同一份代码在不同机器上
// 可能给出不同结果，.mp4/.mkv/.jpg 偶尔查不到，<video>/<img> 就会因为类型不对而不放。
// 这些字面量在 static.go（静态资源）、media.go（缩略图/原始字节）、messages.go
// （消息里的图片一律当 jpg）里反复出现，集中成常量，改一处就够。
const (
	mimeJPEG        = "image/jpeg"
	mimePNG         = "image/png"
	mimeOctetStream = "application/octet-stream"
)
