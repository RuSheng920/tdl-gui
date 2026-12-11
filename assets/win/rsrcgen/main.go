// Copyright (C) 2026 RuSheng920
//
// This file is part of tdl-gui, a fork of tdl that adds a Windows desktop GUI.
// It is original work written for the fork, not derived from upstream tdl.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

// Command rsrcgen 生成 tdl Windows 可执行文件的资源：图标、应用清单、版本信息。
//
// 在 Linux 上就能跑，产出三样东西（全部相对于 tdl 模块根目录）：
//
//	rsrc_windows_amd64.syso   link 进 tdl-gui.exe / tdl.exe 的 COFF 资源对象
//	assets/win/icon.png       256×256 预览图（前端图标也可以拿它当 /icon.png）
//	assets/win/icon.ico       7 个尺寸（16/24/32/48/64/128/256）的 ICO
//
// 用法（在 tdl/ 目录下）：
//
//	go run ./assets/win/rsrcgen                    # 版本取 ./VERSION，name 默认 tdl-gui
//	go run ./assets/win/rsrcgen -name tdl          # 给命令行版生成资源
//	go run ./assets/win/rsrcgen -version 0.22.1    # 临时指定版本（不写回 VERSION）
//	go run ./assets/win/rsrcgen -icon-only         # 只要 icon.png / icon.ico
//
// 版本号的唯一来源是仓库根的 VERSION 文件（scripts/build-win.sh 也只读它）。
// 优先级：-version > $TDL_VERSION > <dir>/VERSION；三个都拿不到就直接失败，
// 免得资源里的版本号和脚本里的默认值各走各的（历史上就是这么漂成 0.20.4 的）。
//
// 图标是纯手绘的：深色圆角方块底 + Telegram 蓝纸飞机 + 向下的下载箭头，
// 用 image 包逐像素 6×6 超采样做抗锯齿，不依赖任何外部素材或转换工具。
// 输出是幂等的：同样的输入每次得到逐字节相同的文件（winres 写资源时所有键都排序，
// 版本信息里不带时间戳）。
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"
)

const (
	// versionFile 是版本号的唯一来源（仓库根）。scripts/build-win.sh 也只读它，
	// 所以这里没有 defaultVersion 常量：以前写死 "0.20.4"、脚本里另写 "0.20.4-win"，
	// 两边各漂各的，交付的 exe 资源里就留下了旧版本号。
	versionFile = "VERSION"
	// defaultName 是 -name 的默认值（图形界面版）。
	defaultName = "tdl-gui"
	sysoName    = "rsrc_windows_amd64.syso"
	iconGroupID = 1 // RT_GROUP_ICON 的 ID，也是 CREATE 窗口时用的图标 ID
	ss          = 6 // 每像素 6×6 超采样
)

// iconSizes 是 .ico 里要放的 7 个尺寸，从 16（任务栏/列表）到 256（大图标视图）。
var iconSizes = []int{16, 24, 32, 48, 64, 128, 256}

func main() {
	var (
		dir      = flag.String("dir", ".", "tdl 模块根目录（写 syso 与 assets/win）")
		verFlag  = flag.String("version", "", "版本号；默认取 $TDL_VERSION，再取 <dir>/"+versionFile)
		nameFlag = flag.String("name", defaultName, "二进制名（不含 .exe）：决定 OriginalFilename / InternalName")
		onlyIcon = flag.Bool("icon-only", false, "只生成 icon.png/icon.ico，不生成 syso")
	)
	flag.Parse()

	name := strings.TrimSpace(*nameFlag)
	if !validName(name) {
		fail("-name 只能由字母/数字/-/_/. 组成，得到 %q", *nameFlag)
	}

	root, err := filepath.Abs(*dir)
	if err != nil {
		fail("解析目录失败: %v", err)
	}

	assetsDir := filepath.Join(root, "assets", "win")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		fail("创建 %s 失败: %v", assetsDir, err)
	}

	// 1) 手绘 7 个尺寸的图标，作为 ICO 与 RT_ICON 的共同来源。
	imgs := make([]image.Image, 0, len(iconSizes))
	for _, size := range iconSizes {
		imgs = append(imgs, drawIcon(size))
	}

	icon, err := winres.NewIconFromImages(imgs)
	if err != nil {
		fail("构造图标失败: %v", err)
	}

	// 2) 导出 png / ico（给仓库里看效果、给前端当 /icon.png）。
	pngPath := filepath.Join(assetsDir, "icon.png")
	if err := writePNG(pngPath, imgs[len(imgs)-1]); err != nil {
		fail("写 %s 失败: %v", pngPath, err)
	}
	icoPath := filepath.Join(assetsDir, "icon.ico")
	if err := writeFile(icoPath, func(f *os.File) error { return icon.SaveICO(f) }); err != nil {
		fail("写 %s 失败: %v", icoPath, err)
	}

	if *onlyIcon {
		fmt.Printf("icon: %s, %s (%d sizes: %v)\n", pngPath, icoPath, len(iconSizes), iconSizes)
		return
	}

	ver := resolveVersion(root, *verFlag)

	// 3) 组装资源集：图标 + 清单 + 版本信息。
	rs := &winres.ResourceSet{}

	if err := rs.SetIcon(winres.ID(iconGroupID), icon); err != nil {
		fail("设置图标资源失败: %v", err)
	}

	rs.SetManifest(winres.AppManifest{
		Description:         "tdl - Telegram Downloader",
		Compatibility:       winres.Win10AndAbove, // Win10/11 共用同一个 supportedOS GUID
		ExecutionLevel:      winres.AsInvoker,     // 普通用户权限运行，不弹 UAC
		DPIAwareness:        winres.DPIPerMonitorV2,
		UseCommonControlsV6: true,
		LongPathAware:       true,
	})

	vi := buildVersionInfo(ver, name)
	rs.SetVersionInfo(vi)

	sysoPath := filepath.Join(root, sysoName)
	if err := writeFile(sysoPath, func(f *os.File) error {
		return rs.WriteObject(f, winres.ArchAMD64)
	}); err != nil {
		fail("写 %s 失败: %v", sysoPath, err)
	}

	info, err := os.Stat(sysoPath)
	if err != nil {
		fail("统计 %s 失败: %v", sysoPath, err)
	}
	fmt.Printf("version: %s (file %s)\n", ver, numericVersion(ver))
	fmt.Printf("name:    %s.exe\n", name)
	fmt.Printf("icon:    %s (%d sizes: %v), %s\n", pngPath, len(iconSizes), iconSizes, icoPath)
	fmt.Printf("syso:    %s (%d bytes, %d resources)\n", sysoPath, info.Size(), rs.Count())
}

// resolveVersion 决定版本号：-version > $TDL_VERSION > <dir>/VERSION。
//
// 三个都拿不到就直接失败。宁可构建报错，也不要让资源里的版本号变成一个
// 没人维护的常量——那个常量（0.20.4）就是这么在交付的 exe 里留了两周的。
func resolveVersion(root, flagValue string) string {
	if v := strings.TrimSpace(flagValue); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("TDL_VERSION")); v != "" {
		return v
	}

	path := filepath.Join(root, versionFile)
	b, err := os.ReadFile(path)
	if err != nil {
		fail("读不到 %s：%v\n请用 -version 或 TDL_VERSION 指定版本，或先创建 %s", path, err, path)
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		fail("%s 是空的", path)
	}
	if strings.ContainsAny(v, " \t\r\n") {
		fail("%s 里必须只有一行版本号，得到 %q", path, v)
	}
	return v
}

// validName 限制 -name 只能是文件名里合法的 ASCII 字符。
//
// 防止 OriginalFilename 被写进路径分隔符或控制字符——Windows 详情页会原样显示它。
func validName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-', c == '_', c == '.':
		default:
			return false
		}
	}
	return true
}

// buildVersionInfo 组装 VERSIONINFO：详情页里看到的 ProductName/FileDescription 等。
//
// name 是这个 exe 的名字（不含 .exe）。哪些字段随 name 变、哪些不变，是有讲究的：
//
//	随 name 变（OriginalFilename / InternalName）——这两个字段回答的是
//	  「这个文件是什么」，Windows 详情页拿它们和文件名对不上会很奇怪。
//	  以前它们被写死成 tdl-gui.exe，而同一个 syso 被 link 进两个 exe，
//	  于是 tdl.exe 的属性页声称自己是 tdl-gui.exe。
//	随 name 变（ProductName / Comments）——ProductName 写「tdl GUI」对命令行版
//	  是错的；Comments 同理。改成由 name 派生。
//	保持不变（CompanyName / LegalCopyright / FileDescription）——两个 exe 是
//	  同一份源码、同一个作者、同一份许可证、同一个程序；详情页的「说明」栏
//	  写「tdl - Telegram Downloader」对两个都成立，不该因 exe 名字不同而变化。
func buildVersionInfo(ver, name string) version.Info {
	vi := version.Info{}
	vi.Type = version.App

	vi.SetFileVersion(numericVersion(ver)) // 「文件版本」4 段数字
	vi.SetProductVersion(strings.TrimSpace(ver))

	const lang = version.LangDefault // en-US，Windows 资源管理器默认读这个
	for k, v := range map[string]string{
		version.ProductName:      productName(name),
		version.FileDescription:  "tdl - Telegram Downloader",
		version.CompanyName:      "tdl-gui contributors",
		version.LegalCopyright:   "AGPL-3.0-or-later · tdl-gui, fork of github.com/iyear/tdl",
		version.OriginalFilename: name + ".exe",
		version.InternalName:     name,
		version.Comments:         comments(name),
	} {
		if err := vi.Set(lang, k, v); err != nil {
			fail("设置版本字段 %s 失败: %v", k, err)
		}
	}
	return vi
}

// productName 给出「产品」名：图形界面版是 tdl GUI，其余（tdl.exe）就是 tdl。
//
// 按名字判断而不是加一个 -product 开关：ProductName 只有两个合法取值，
// 派生比多一个容易填错的参数可靠。
func productName(name string) string {
	if name == defaultName {
		return "tdl GUI"
	}
	return "tdl"
}

// comments 是详情页的「备注」：图形界面版说明它带窗口外壳，命令行版不带。
func comments(name string) string {
	if name == defaultName {
		return "Telegram downloader with a Windows GUI (WebView2)"
	}
	return "Telegram downloader (command line)"
}

// numericVersion 把 "0.20.4-win" 这类版本号截成 "0.20.4.0" 的四段数字形式。
func numericVersion(ver string) string {
	var parts [4]int
	field := 0
	cur := -1 // 当前段是否已开始
	for i := 0; i < len(ver) && field < 4; i++ {
		c := ver[i]
		switch {
		case c >= '0' && c <= '9':
			if cur < 0 {
				cur = 0
			}
			cur = cur*10 + int(c-'0')
			parts[field] = cur
		case c == '.':
			field++
			cur = -1
		default:
			// 遇到 "-win"、"+meta" 之类就停止
			field = 4
		}
	}
	return fmt.Sprintf("%d.%d.%d.%d", parts[0], parts[1], parts[2], parts[3])
}

// --- 图标绘制 ---------------------------------------------------------------

var (
	bgTop    = color.NRGBA{0x18, 0x23, 0x31, 0xFF} // 深蓝灰，渐变顶
	bgBottom = color.NRGBA{0x06, 0x0B, 0x12, 0xFF} // 近黑，渐变底
	glow     = color.NRGBA{0x2A, 0xAB, 0xEE, 0x2E} // 纸飞机后面的蓝色辉光

	planeHi = color.NRGBA{0x66, 0xDA, 0xFC, 0xFF} // 纸飞机：机头一侧的亮青蓝
	planeLo = color.NRGBA{0x1B, 0x7C, 0xC4, 0xFF} // 左翼尖一侧的深蓝

	arrowHi = color.NRGBA{0xFF, 0xFF, 0xFF, 0xFF} // 下载箭头：纯白
	arrowLo = color.NRGBA{0xC9, 0xE7, 0xFF, 0xFF} // 箭头尖稍暗，避免死白
)

// planePoly 是纸飞机剪影：机头 → 尾尖 → 折点 → 左翼尖，凹多边形（尾底 V 形缺口）。
var planePoly = [][2]float64{
	{0.865, 0.155}, // 机头（右上）
	{0.560, 0.520}, // 尾尖
	{0.455, 0.350}, // 折点：机腹的 V 形缺口
	{0.135, 0.425}, // 左翼尖
}

const (
	arrowStemHalf = 0.060 // 箭杆半宽
	arrowStemTop  = 0.600 // 箭杆起点
	arrowHeadTop  = 0.725 // 箭头两翼的 y
	arrowTipY     = 0.895 // 箭尖
	arrowHeadHalf = 0.190 // 箭头半宽
	roundRadius   = 0.222 // 圆角方块半径
	planeSpan     = 0.62  // 纸飞机渐变轴长度（用于归一化）
)

// drawIcon 画一张 size×size 的图标，返回 NRGBA 图（未覆盖的像素全透明）。
func drawIcon(size int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	inv := 1 / float64(size)
	n := float64(ss * ss)

	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var covBG, covPlane, covArrow float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					x := (float64(px) + (float64(sx)+0.5)/ss) * inv
					y := (float64(py) + (float64(sy)+0.5)/ss) * inv
					if !inRoundedRect(x, y, roundRadius) {
						continue
					}
					covBG++
					if inPolygon(x, y, planePoly) {
						covPlane++
					}
					if inArrow(x, y) {
						covArrow++
					}
				}
			}
			if covBG == 0 {
				img.SetNRGBA(px, py, color.NRGBA{})
				continue
			}

			// 底色：竖直渐变 + 以 (0.5,0.33) 为中心的蓝色辉光
			cx, cy := (float64(px)+0.5)*inv, (float64(py)+0.5)*inv
			c := lerpColor(bgTop, bgBottom, cy)
			d := math.Hypot(cx-0.5, cy-0.33)
			c = blend(c, glow, clamp01(1-d/0.62)*alphaOf(glow))

			// 纸飞机：沿「机头 → 左翼尖」的斜向渐变
			if covPlane > 0 {
				t := clamp01(((0.865-cx)*0.55 + (cy-0.155)*0.45) / planeSpan)
				c = blend(c, lerpColor(planeHi, planeLo, t), covPlane/covBG)
			}
			// 下载箭头：竖直渐变，压在最上层
			if covArrow > 0 {
				t := clamp01((cy - arrowStemTop) / (arrowTipY - arrowStemTop))
				c = blend(c, lerpColor(arrowHi, arrowLo, t), covArrow/covBG)
			}

			c.A = uint8(math.Round(covBG / n * 255))
			img.SetNRGBA(px, py, c)
		}
	}
	return img
}

// inRoundedRect 判断点是否落在铺满画布的圆角方块内。
func inRoundedRect(x, y, r float64) bool {
	if x < 0 || x > 1 || y < 0 || y > 1 {
		return false
	}
	// 把点夹到「圆角矩形内缩 r 后的矩形」上，得到最近的圆弧圆心
	cx := math.Max(r, math.Min(x, 1-r))
	cy := math.Max(r, math.Min(y, 1-r))
	return math.Hypot(x-cx, y-cy) <= r
}

// inPolygon 用射线法判断点是否在（可凹的）多边形内。
func inPolygon(x, y float64, pts [][2]float64) bool {
	inside := false
	for i, j := 0, len(pts)-1; i < len(pts); j, i = i, i+1 {
		xi, yi := pts[i][0], pts[i][1]
		xj, yj := pts[j][0], pts[j][1]
		if (yi > y) != (yj > y) && x < (xj-xi)*(y-yi)/(yj-yi)+xi {
			inside = !inside
		}
	}
	return inside
}

// inTriangle 用重心坐标判断点是否在三角形内（含边界）。
func inTriangle(x, y float64, t [3][2]float64) bool {
	ax, ay := t[0][0], t[0][1]
	bx, by := t[1][0], t[1][1]
	cx, cy := t[2][0], t[2][1]
	d := (by-cy)*(ax-cx) + (cx-bx)*(ay-cy)
	if d == 0 {
		return false
	}
	w1 := ((by-cy)*(x-cx) + (cx-bx)*(y-cy)) / d
	w2 := ((cy-ay)*(x-cx) + (ax-cx)*(y-cy)) / d
	w3 := 1 - w1 - w2
	return w1 >= 0 && w2 >= 0 && w3 >= 0
}

// inArrow 判断点是否落在下载箭头（矩形箭杆 + 三角箭头）内。
func inArrow(x, y float64) bool {
	if y >= arrowStemTop && y <= arrowHeadTop && math.Abs(x-0.5) <= arrowStemHalf {
		return true
	}
	return inTriangle(x, y, [3][2]float64{
		{0.5, arrowTipY},
		{0.5 - arrowHeadHalf, arrowHeadTop},
		{0.5 + arrowHeadHalf, arrowHeadTop},
	})
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// alphaOf 把 8bit alpha 换成 0..1。
func alphaOf(c color.NRGBA) float64 { return float64(c.A) / 255 }

func lerpColor(a, b color.NRGBA, t float64) color.NRGBA {
	t = clamp01(t)
	return color.NRGBA{
		R: uint8(math.Round(float64(a.R) + (float64(b.R)-float64(a.R))*t)),
		G: uint8(math.Round(float64(a.G) + (float64(b.G)-float64(a.G))*t)),
		B: uint8(math.Round(float64(a.B) + (float64(b.B)-float64(a.B))*t)),
		A: uint8(math.Round(float64(a.A) + (float64(b.A)-float64(a.A))*t)),
	}
}

// blend 把 src 以覆盖率 a（0..1）叠在 dst 上。
func blend(dst, src color.NRGBA, a float64) color.NRGBA {
	return lerpColor(dst, src, clamp01(a))
}

// --- 文件输出 ---------------------------------------------------------------

func writePNG(path string, img image.Image) error {
	return writeFile(path, func(f *os.File) error {
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		return enc.Encode(f, img)
	})
}

func writeFile(path string, fn func(*os.File) error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := fn(f); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "rsrcgen: "+format+"\n", args...)
	os.Exit(1)
}
