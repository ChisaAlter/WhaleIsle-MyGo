//go:build !windows

package renderpolicy

// DefaultThemeTextFamily mirrors ui-theme/src/styles/base.css. MyGo resolves the
// comma-separated families in order, including CJK fallbacks after system sans.
const DefaultThemeTextFamily = "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Helvetica Neue', Helvetica, Arial, sans-serif"
