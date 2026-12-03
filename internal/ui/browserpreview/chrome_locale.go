package browserpreview

import "whaleisle/internal/ui/i18n"

func browserChromeLabel(zh, en string) string {
	if i18n.Speaks("en") {
		return en
	}
	return zh
}

// previewZhCatalog and previewEnCatalog mirror
// @deepseek-ai/dsh-client-ui-preview/lib/types/client/locales.js.
var previewZhCatalog = map[string]string{
	"title":                 "浏览器",
	"placeholder":           "搜索或输入 URL",
	"unavailable":           "浏览器预览仅在桌面应用中可用。",
	"guideDescription":      "在桌面端浏览本地应用或网页。",
	"empty":                 "输入本地应用或 URL。",
	"rejected":              "无效的 URL 或不支持的协议。",
	"operationFailed":       "浏览器操作失败，请重试。",
	"dismissFeedback":       "关闭提示",
	"unreachable":           "无法打开此网站。",
	"navigation":            "导航",
	"back":                  "后退",
	"forward":               "前进",
	"reload":                "刷新",
	"stop":                  "停止",
	"external":              "在系统浏览器打开",
	"devtools":              "开发者工具",
	"more":                  "更多",
	"discovered":            "发现的本地服务",
	"hardReload":            "强制刷新",
	"pipOpen":               "打开独立预览窗口",
	"pipClose":              "关闭独立预览窗口",
	"deviceToolbarShow":     "显示设备工具栏",
	"deviceToolbarHide":     "隐藏设备工具栏",
	"pick":                  "选取元素",
	"recordStart":           "开始录制",
	"recordStop":            "停止录制",
	"screenshot":            "截图",
	"appearance":            "外观",
	"appearanceSystem":      "系统",
	"appearanceLight":       "浅色",
	"appearanceDark":        "深色",
	"zoomOut":               "缩小",
	"zoomIn":                "放大",
	"zoomReset":             "重置",
	"clearCookies":          "清除 Cookie",
	"clearCache":            "清除缓存",
	"miniOpen":              "悬浮预览（浮在聊天区）",
	"miniTitle":             "悬浮预览",
	"miniRestore":           "在右侧栏打开",
	"miniClose":             "关闭悬浮预览",
	"deviceToolbarAria":     "设备工具栏",
	"viewportWidth":         "视口宽度",
	"viewportHeight":        "视口高度",
	"viewportRotate":        "旋转视口",
	"viewportPreset":        "设备预设",
	"viewportDimensions":    "视口尺寸",
	"viewportLock":          "锁定宽高比",
	"viewportUnlock":        "解锁宽高比",
	"viewportResponsive":    "自适应",
	"viewportRailWest":      "从左边缘调整视口大小",
	"viewportRailEast":      "从右边缘调整视口大小",
	"viewportRailSouth":     "从下边缘调整视口大小",
	"viewportRailSouthwest": "从左下角调整视口大小",
	"viewportRailSoutheast": "从右下角调整视口大小",
}

var previewEnCatalog = map[string]string{
	"title":                 "Browser",
	"placeholder":           "Search or enter URL",
	"unavailable":           "Browser previews are only available in the desktop app.",
	"guideDescription":      "Browse local apps or web pages in the desktop app.",
	"empty":                 "Open a local app or URL.",
	"rejected":              "Invalid URL or unsupported protocol.",
	"operationFailed":       "The browser action failed. Please try again.",
	"dismissFeedback":       "Dismiss notification",
	"unreachable":           "This site can't be reached.",
	"navigation":            "Navigation",
	"back":                  "Back",
	"forward":               "Forward",
	"reload":                "Reload",
	"stop":                  "Stop",
	"external":              "Open in system browser",
	"devtools":              "Developer tools",
	"more":                  "More",
	"discovered":            "Discovered local servers",
	"hardReload":            "Hard reload",
	"pipOpen":               "Open separate preview window",
	"pipClose":              "Close separate preview window",
	"deviceToolbarShow":     "Show device toolbar",
	"deviceToolbarHide":     "Hide device toolbar",
	"pick":                  "Pick element",
	"recordStart":           "Start recording",
	"recordStop":            "Stop recording",
	"screenshot":            "Screenshot",
	"appearance":            "Appearance",
	"appearanceSystem":      "System",
	"appearanceLight":       "Light",
	"appearanceDark":        "Dark",
	"zoomOut":               "Zoom out",
	"zoomIn":                "Zoom in",
	"zoomReset":             "Reset",
	"clearCookies":          "Clear cookies",
	"clearCache":            "Clear cache",
	"miniOpen":              "Float preview over chat",
	"miniTitle":             "Floating preview",
	"miniRestore":           "Open in right panel",
	"miniClose":             "Close floating preview",
	"deviceToolbarAria":     "Device toolbar",
	"viewportWidth":         "Viewport width",
	"viewportHeight":        "Viewport height",
	"viewportRotate":        "Rotate viewport",
	"viewportPreset":        "Device preset",
	"viewportDimensions":    "Viewport dimensions",
	"viewportLock":          "Lock aspect ratio",
	"viewportUnlock":        "Unlock aspect ratio",
	"viewportSoutheast":     "Drag to resize viewport height and width",
	"viewportResponsive":    "Responsive",
	"viewportRailWest":      "Resize viewport from the left edge",
	"viewportRailEast":      "Resize viewport from the right edge",
	"viewportRailSouth":     "Resize viewport from the bottom edge",
	"viewportRailSouthwest": "Resize viewport from the bottom-left corner",
	"viewportRailSoutheast": "Resize viewport from the bottom-right corner",
}

// documentPreviewZhCatalog and documentPreviewEnCatalog mirror
// @deepseek-ai/dsh-client-ui-sidebar-documentpreview/lib/types/client/locales.js.
var documentPreviewZhCatalog = map[string]string{
	"loading":              "文档渲染中...",
	"loadMore":             "加载更多",
	"changed":              "文件已更新，当前显示为旧内容",
	"reloadNow":            "重新载入",
	"reload":               "重新读取文件",
	"autoRefresh":          "自动刷新",
	"autoRefresh.enable":   "开启自动刷新",
	"autoRefresh.disable":  "关闭自动刷新",
	"wrap.enable":          "自动换行",
	"wrap.disable":         "取消换行",
	"wrap.aria":            "自动换行",
	"openWith":             "打开方式",
	"viewer.text":          "纯文本",
	"resourceUnavailable":  "文件资源服务不可用",
	"rendererUnavailable":  "预览器 {name} 不可用",
	"unsupportedFile":      "该格式文件暂时无法预览",
	"error.notFound":       "文件不存在，可能已被移动或删除",
	"error.tooLarge":       "单页内容超过 {limit} 上限，无法读取",
	"error.notText":        "该格式文件暂时无法预览",
	"error.notRegularFile": "该路径不是普通文件，没有可显示的内容",
	"error.unavailable":    "读取失败：{message}",
	"retry":                "重试",
	"dismissFeedback":      "关闭提示",
}

var documentPreviewEnCatalog = map[string]string{
	"loading":              "Rendering document...",
	"loadMore":             "Load more",
	"changed":              "The file has changed, showing the previous content.",
	"reloadNow":            "Reload",
	"reload":               "Read the file again",
	"autoRefresh":          "Auto refresh",
	"autoRefresh.enable":   "Enable auto refresh",
	"autoRefresh.disable":  "Disable auto refresh",
	"wrap.enable":          "Turn on line wrap",
	"wrap.disable":         "Turn off line wrap",
	"wrap.aria":            "Line wrap",
	"openWith":             "Open with",
	"viewer.text":          "Plain text",
	"resourceUnavailable":  "The file resource service is unavailable.",
	"rendererUnavailable":  "The {name} preview is unavailable.",
	"unsupportedFile":      "Preview is not available for this file type yet.",
	"error.notFound":       "File not found. It may have been moved or deleted.",
	"error.tooLarge":       "This page exceeds the {limit} limit and cannot be read.",
	"error.notText":        "Preview is not available for this file type yet.",
	"error.notRegularFile": "Not a regular file, nothing to display.",
	"error.unavailable":    "Read failed: {message}",
	"retry":                "Retry",
	"dismissFeedback":      "Dismiss notification",
}

func browserCatalogLookup(zhMap, enMap map[string]string, key string) string {
	if i18n.Speaks("en") {
		if v, ok := enMap[key]; ok {
			return v
		}
	}
	if v, ok := zhMap[key]; ok {
		return v
	}
	return key
}

func browserPreviewText(key string) string {
	return browserCatalogLookup(previewZhCatalog, previewEnCatalog, key)
}

func documentPreviewText(key string) string {
	return browserCatalogLookup(documentPreviewZhCatalog, documentPreviewEnCatalog, key)
}
