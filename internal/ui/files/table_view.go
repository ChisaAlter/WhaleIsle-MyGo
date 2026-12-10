package files

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	fonttheme "whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

func requestTablePage(m Model, request workspacefs.XLSXPageRequest) {
	tab := selectedTab(m)
	if tab == nil || !isTablePreviewPath(tab.Path) {
		return
	}
	tab.tableRequest = request
	tab.tableSelectionKind = "cell"
	tab.tableRows = ui.ListState{}
	beginTextRead(m)
}

func paintTableControls(c *ui.Context, m Model, muted ui.Color) {
	colors := fonttheme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	tab := selectedTab(m)
	if tab == nil || !isTablePreviewPath(tab.Path) {
		return
	}
	ui.Text(c, label("只读 XLS/XLSX/CSV/TSV；每页最多 60 行 × 16 列。文件 ≤16 MiB，XLSX XML 单片 ≤8 MiB/合计 ≤32 MiB，单元格 ≤64 KiB，每页内容 ≤1 MiB。公式栏显示可用的 XLSX 原公式，结果使用已存储值；常见日期、时间、百分比与数字格式参与显示，未支持格式保留原值。", "Read-only XLS/XLSX/CSV/TSV; up to 60 rows × 16 columns per page. File ≤16 MiB; XLSX XML ≤8 MiB/part and ≤32 MiB total; cell ≤64 KiB; page values ≤1 MiB. The formula bar shows available XLSX formula text; results remain stored values. Common date, time, percent and number formats are displayed; unsupported formats retain raw values.")).FontSize(fonttheme.InterfaceSize(10)).TextColor(muted).Padding(0, design.Sp(3), design.Sp(1), design.Sp(3))
	ui.Text(c, label("XLS 仅提供已存储值和数字格式；字体、对齐及公式文本可能缺失。CSV/TSV 没有工作簿样式。不会计算公式。", "XLS provides stored values and number formats; font, alignment and formula text may be unavailable. CSV/TSV has no workbook styling. Formulas are never calculated.")).FontSize(10).TextColor(muted).Padding(0, design.Sp(3), design.Sp(1), design.Sp(3))
	page := tab.tablePage
	if page == nil {
		return
	}
	blocked := tab.readLoading || tab.readBlocked
	ui.Row(c).Wrap().Gap(design.Sp(1.5)).Padding(0, design.Sp(3), design.Sp(1), design.Sp(3)).Children(func() {
		options := make([]coss.SelectOption, 0, len(page.Sheets))
		selected := ""
		for i, sheet := range page.Sheets {
			option := fmt.Sprintf("%d. %s", i+1, sheet.Name)
			options = append(options, coss.SelectOption{Value: option, Label: option})
			if sheet.ID == page.Request.Sheet {
				selected = option
			}
		}
		if coss.Select(c, &selected, options, coss.SelectOptions{Size: coss.InputSM, Disabled: tab.readLoading}).Changed() {
			for i, option := range options {
				if option.Value == selected {
					requestTablePage(m, workspacefs.XLSXPageRequest{Sheet: page.Sheets[i].ID, Version: page.Version})
					break
				}
			}
		}
		if widgets.Button(c, colors, label("上一行页", "Previous rows"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Disabled(blocked || page.Request.Row == 0).Clicked() {
			req := page.Request
			req.Row = max(0, req.Row-req.Rows)
			requestTablePage(m, req)
		}
		if widgets.Button(c, colors, label("下一行页", "Next rows"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Disabled(blocked || page.Request.Row+page.Request.Rows >= page.TotalRows).Clicked() {
			req := page.Request
			req.Row += req.Rows
			requestTablePage(m, req)
		}
		if widgets.Button(c, colors, label("上一列页", "Previous columns"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Disabled(blocked || page.Request.Column == 0).Clicked() {
			req := page.Request
			req.Column = max(0, req.Column-req.Columns)
			requestTablePage(m, req)
		}
		if widgets.Button(c, colors, label("下一列页", "Next columns"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Disabled(blocked || page.Request.Column+page.Request.Columns >= page.TotalColumns).Clicked() {
			req := page.Request
			req.Column += req.Columns
			requestTablePage(m, req)
		}
		if widgets.Button(c, colors, label("复制本页原始 TSV", "Copy raw page TSV"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Disabled(blocked || page.Problem != "").Clicked() {
			mygo.Clipboard.WriteText(page.TSV)
		}
		if widgets.Button(c, colors, label("复制本页显示 TSV", "Copy displayed page TSV"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Disabled(blocked || page.Problem != "").Clicked() {
			mygo.Clipboard.WriteText(page.DisplayTSV)
		}
	})
	if len(page.Cells) > 0 {
		ui.Row(c).Wrap().Gap(design.Sp(1.5)).Padding(0, design.Sp(3), design.Sp(1), design.Sp(3)).Children(func() {
			cells := make([]coss.SelectOption, 0, len(page.Cells))
			for _, cell := range page.Cells {
				cells = append(cells, coss.SelectOption{Value: cell.Address, Label: cell.Address})
			}
			if !tableAddressInPage(page, tab.tableCell) {
				tab.tableCell = cells[0].Value
				tab.tableSelectionKind = "cell"
			}
			if coss.Select(c, &tab.tableCell, cells, coss.SelectOptions{Size: coss.InputSM, Disabled: blocked}).Changed() {
				tab.tableSelectionKind = "cell"
			}

			if widgets.Button(c, colors, label("复制单元格显示值", "Copy displayed cell value"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Disabled(blocked).Clicked() {
				for _, cell := range page.Cells {
					if cell.Address == tab.tableCell {
						mygo.Clipboard.WriteText(cell.DisplayValue)
						break
					}
				}
			}
			if widgets.Button(c, colors, label("复制单元格原文", "Copy original cell value"), widgets.ButtonSpec{Variant: widgets.ButtonToolbar, Size: widgets.ButtonSmall}).Disabled(blocked).Clicked() {
				for _, cell := range page.Cells {
					if cell.Address == tab.tableCell {
						mygo.Clipboard.WriteText(cell.Value)
						break
					}
				}
			}
		})
	}
}
