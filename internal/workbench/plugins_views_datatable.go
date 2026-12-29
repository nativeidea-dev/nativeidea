package workbench

import (
	"fmt"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base/datatable"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type pluginTableCellEdit struct {
	row      int
	col      int
	colKey   string
	colTitle string
}

func pluginIntPtr(v int) *int {
	return &v
}

func pluginTableCellAt(t pluginapi.ViewDataTable, row, col int) (pluginapi.ViewTableCell, bool) {
	if row < 0 || row >= len(t.Rows) || col < 0 || col >= len(t.Rows[row]) {
		return pluginapi.ViewTableCell{}, false
	}
	return t.Rows[row][col], true
}

func pluginTableColumnAlign(align string) datatable.Align {
	switch strings.ToLower(strings.TrimSpace(align)) {
	case pluginapi.TableAlignRight:
		return datatable.AlignEndColumn
	case pluginapi.TableAlignCenter:
		return datatable.AlignCenterColumn
	default:
		return datatable.AlignStartColumn
	}
}

func pluginTableJustify(align string) core.Justify {
	switch strings.ToLower(strings.TrimSpace(align)) {
	case pluginapi.TableAlignRight:
		return core.JustifyEnd
	case pluginapi.TableAlignCenter:
		return core.JustifyCenter
	default:
		return core.JustifyStart
	}
}

func pluginTableTextAlign(align string) core.TextAlign {
	switch strings.ToLower(strings.TrimSpace(align)) {
	case pluginapi.TableAlignRight:
		return core.TextAlignEnd
	case pluginapi.TableAlignCenter:
		return core.TextAlignCenter
	default:
		return core.TextAlignStart
	}
}

func pluginDataTableStyles(cx *core.Scope) func() datatable.Styles {
	return ui.Themed(cx, func() datatable.Styles {
		p := cx.Palette()
		line := role(cx, "line")()
		raised := role(cx, "raised")()
		muted := role(cx, "textMuted")()
		selectedChevron := &core.Style{Color: p.Text, Opacity: core.Alpha(1)}
		chevron := core.Style{Color: muted, Opacity: core.Alpha(0.65), Selected: selectedChevron}
		return datatable.Styles{
			Header:             core.Style{Background: raised, Color: muted, Borders: core.Edges{Bottom: 1}, BorderColor: line},
			HeaderCell:         core.Style{Padding: core.Edges{Left: 8, Right: 4}, Borders: core.Edges{Right: 1}, BorderColor: line},
			HeaderContent:      core.Style{Gap: 4},
			HeaderCellSelected: core.Style{Background: p.Accent.Faded(0.10)},
			HeaderCellDragging: core.Style{Opacity: core.Alpha(0.5)},
			SortIndicator:      core.Style{CornerRadius: 4, Color: muted, Hover: &core.Style{Background: p.SurfaceHover}},
			SortAscending:      chevron,
			SortDescending:     chevron,
			ResizeHandle:       core.Style{Background: line},
			MoveIndicator:      core.Style{Background: p.Accent},
			Row:                core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: line},
			RowOdd:             core.Style{Background: raised.Faded(0.45)},
			RowHover:           core.Style{Background: p.SurfaceHover},
			RowSelected:        core.Style{Background: p.Selection},
			RowActive:          core.Style{Background: raised},
			Cell:               core.Style{Padding: core.All(core.Zero), Borders: core.Edges{Right: 1}, BorderColor: line},
			CellSelected:       core.Style{BorderWidth: 1, BorderColor: p.Accent},
			CellColumnSelected: core.Style{Background: p.Accent.Faded(0.08)},
			CellActive:         core.Style{BorderWidth: 1, BorderColor: p.Accent.Faded(0.55)},
			RowHeader:          core.Style{Color: muted, Background: raised.Faded(0.6), Borders: core.Edges{Right: 1}, BorderColor: line},
			RowHeaderCorner:    core.Style{Background: raised, Borders: core.Edges{Right: 1, Bottom: 1}, BorderColor: line},
			FixedEdge:          core.Style{Background: line},
			CellTooltip:        core.Style{Background: p.Colors["popup"], Color: p.Text, BorderWidth: 1, BorderColor: p.Colors["popupBorder"], CornerRadius: 4, Padding: core.Symmetric(4, 8), FontSize: labelSize},
		}
	})
}

func (w *workbench) renderPluginDataTable(
	cx *core.Scope,
	surface *pluginViewSurface,
	popupHost *popupMenu,
	testID, nodeID string,
	nodeAt func() pluginapi.ViewNode,
	inFill bool,
) core.Node {
	trimmedID := strings.TrimSpace(nodeID)
	var tableGet func() pluginapi.ViewDataTable
	var tableGetUntracked func() pluginapi.ViewDataTable
	if entry := surface.tableEntry(trimmedID); entry != nil {
		sig := entry.sig
		tableGet = sig.Get
		tableGetUntracked = sig.GetUntracked
	} else {
		// Anonymous / empty-ID tables follow nodeAt().Table reactively without
		// allocating any root-scoped signal on w.cx.
		tableGet = func() pluginapi.ViewDataTable {
			if t := nodeAt().Table; t != nil {
				return sanitizePluginDataTable(*t)
			}
			return pluginapi.ViewDataTable{}
		}
		tableGetUntracked = func() pluginapi.ViewDataTable {
			return core.Untracked(cx, tableGet)
		}
	}

	editingCell := core.NewSignal[*pluginTableCellEdit](cx, nil)
	editText := core.NewSignal(cx, "")
	tableFocused := core.NewSignal(cx, false)
	tableRef := &datatable.Ref{}
	var lastPressed datatable.Selection = datatable.NoTableSelection

	startEditCell := func(row, col int) {
		t := tableGetUntracked()
		if !t.Editable || row < 0 || row >= len(t.Rows) || col < 0 || col >= len(t.Columns) {
			return
		}
		colDef := t.Columns[col]
		if !colDef.Editable {
			return
		}
		cellVal := ""
		if vc, ok := pluginTableCellAt(t, row, col); ok && !vc.IsNull {
			cellVal = vc.Value
		}
		editText.Set(cellVal)
		editingCell.Set(&pluginTableCellEdit{
			row:      row,
			col:      col,
			colKey:   colDef.Key,
			colTitle: pluginFirstNonEmpty(colDef.Title, colDef.Key),
		})
	}

	commitEditCell := func(setNull bool) {
		ed := editingCell.GetUntracked()
		if ed == nil {
			return
		}
		val := ""
		if !setNull {
			val = editText.GetUntracked()
		}
		editingCell.Set(nil)
		w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
			NodeID:    trimmedID,
			EventType: pluginapi.ViewEventEditCell,
			ColumnKey: ed.colKey,
			Row:       pluginIntPtr(ed.row),
			Column:    pluginIntPtr(ed.col),
			Value:     val,
			SetNull:   setNull,
		})
	}

	cancelEditCell := func() {
		editingCell.Set(nil)
	}

	currentSelectionMeta := func() (*int, *int, []int) {
		t := tableGetUntracked()
		if t.MultiSelect {
			rows := tableRef.SelectedRows()
			var rPtr, cPtr *int
			if len(rows) > 0 {
				rPtr = pluginIntPtr(rows[0])
			} else if lastPressed.Row >= 0 {
				rPtr = pluginIntPtr(lastPressed.Row)
			}
			if lastPressed.Column >= 0 {
				cPtr = pluginIntPtr(lastPressed.Column)
			}
			return rPtr, cPtr, slices.Clone(rows)
		}
		sel := tableRef.Selection()
		var rPtr, cPtr *int
		var rows []int
		if sel.Row >= 0 {
			rPtr = pluginIntPtr(sel.Row)
			rows = []int{sel.Row}
		}
		if sel.Column >= 0 {
			cPtr = pluginIntPtr(sel.Column)
		}
		return rPtr, cPtr, rows
	}

	tr := locales.For(cx)
	editBar := core.Show{
		When: func() bool { return editingCell.Get() != nil },
		Then: func(cx *core.Scope) core.Node {
			return core.View{
				TestID: testID + ".edit",
				Style:  row.Merge(core.Style{Padding: core.Symmetric(4, 8), Gap: 6, FlexShrink: core.NoShrink}),
				StyleFunc: func() core.Style {
					return core.Style{
						Background:  role(cx, "raised")(),
						Borders:     core.Edges{Bottom: 1},
						BorderColor: role(cx, "line")(),
					}
				},
				OnKeyDown: func(e core.KeyEvent) bool {
					if e.Key == "escape" {
						cancelEditCell()
						return true
					}
					return false
				},
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string {
							ed := editingCell.Get()
							if ed == nil {
								return ""
							}
							return fmt.Sprintf("#%d · %s", ed.row+1, ed.colTitle)
						},
						Style: core.Style{FontWeight: ui.Semibold, FlexShrink: core.NoShrink},
						StyleFunc: func() core.Style {
							return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
						},
					},
					ui.Input{
						TestID:    testID + ".edit.input",
						Label:     "Cell value",
						AutoFocus: true,
						Value:     editText.Get,
						OnChange:  editText.Set,
						OnSubmit:  func(string) { commitEditCell(false) },
						Style:     core.Style{FlexGrow: 1, Height: core.Pt(24), Padding: core.Symmetric(0, 6), FontSize: labelSize},
					},
					ui.Button{
						TestID:  testID + ".edit.confirm",
						Text:    tr.Apply(),
						Variant: ui.ButtonPrimary,
						Style:   core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, FlexShrink: core.NoShrink},
						OnPress: func() { commitEditCell(false) },
					},
					ui.Button{
						TestID:  testID + ".edit.null",
						Text:    "NULL",
						Variant: ui.ButtonOutline,
						Style:   core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, FlexShrink: core.NoShrink},
						OnPress: func() { commitEditCell(true) },
					},
					ui.Button{
						TestID:  testID + ".edit.cancel",
						Text:    tr.Cancel(),
						Variant: ui.ButtonGhost,
						Style:   core.Style{Height: core.Pt(24), Padding: core.Symmetric(0, 8), CornerRadius: 4, FlexShrink: core.NoShrink},
						OnPress: cancelEditCell,
					},
				},
			}
		},
	}

	type tableConfig struct {
		rowHeader   bool
		multiSelect bool
	}
	cfgMemo := core.NewMemo(cx, func() tableConfig {
		t := tableGet()
		return tableConfig{rowHeader: t.RowHeader, multiSelect: t.MultiSelect}
	})

	gridNode := core.Dynamic(func(cx *core.Scope) core.Node {
		cfg := cfgMemo.Get()
		return datatable.DataTable{
			Ref:             tableRef,
			TestID:          testID,
			Label:           pluginFirstNonEmpty(trimmedID, "Data table"),
			RowHeight:       26,
			HeaderHeight:    28,
			FontSize:        labelSize,
			RowHeader:       cfg.rowHeader,
			NoRowHeader:     !cfg.rowHeader,
			MultiSelect:     cfg.multiSelect,
			Stripe:          func() bool { return true },
			CellSelect:      func() bool { return tableGet().CellSelect },
			CellRangeSelect: true,
			Columns: func() []datatable.Column {
				t := tableGet()
				cols := make([]datatable.Column, len(t.Columns))
				for i, c := range t.Columns {
					cols[i] = datatable.Column{
						Key:        c.Key,
						Title:      pluginFirstNonEmpty(c.Title, c.Key),
						Width:      core.Points(c.Width),
						Align:      pluginTableColumnAlign(c.Align),
						Sortable:   c.Sortable,
						Fixed:      c.Fixed,
						FitPadding: 20,
					}
				}
				return cols
			},
			RowCount: func() int {
				return len(tableGet().Rows)
			},
			Text: func(row, col int) string {
				vc, ok := pluginTableCellAt(tableGet(), row, col)
				if !ok {
					return ""
				}
				if vc.IsNull {
					return "NULL"
				}
				return vc.Value
			},
			CellTooltip: func(row, col int) string {
				vc, ok := pluginTableCellAt(tableGet(), row, col)
				if !ok {
					return ""
				}
				return vc.Tooltip
			},
			Sort: func() datatable.Sort {
				t := tableGet()
				if t.Sort == nil {
					return datatable.Sort{}
				}
				return datatable.Sort{Key: t.Sort.ColumnKey, Descending: t.Sort.Descending}
			},
			Loading: func() bool { return tableGet().Loading },
			HasMore: func() bool {
				t := tableGet()
				offset := max(0, t.PageOffset)
				return t.TotalRows > offset+len(t.Rows)
			},
			LoadingView: core.View{
				TestID: testID + ".loading",
				Style:  fill.Merge(center),
				StyleFunc: func() core.Style {
					return core.Style{Background: cx.Palette().Surface.Faded(0.65)}
				},
				Children: []core.Node{
					ui.Spinner{Size: 20, Label: tr.PluginStageResolving()},
				},
			},
			Empty: core.View{
				TestID: testID + ".empty",
				Style:  fill.Merge(center).Merge(core.Style{Padding: core.All(16)}),
				Children: []core.Node{
					core.Text{
						ContentFunc: func() string { return tableGet().EmptyText },
						StyleFunc: func() core.Style {
							return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "textMuted")()})
						},
					},
				},
			},
			RenderHeaderCell: func(cx *core.Scope, header func() datatable.HeaderCell) core.Node {
				typeLabel := func() string {
					h := header()
					t := tableGet()
					if h.Column >= 0 && h.Column < len(t.Columns) {
						return t.Columns[h.Column].TypeLabel
					}
					return ""
				}
				return core.View{
					Style: row.Merge(core.Style{Gap: 5, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}),
					Children: []core.Node{
						core.Text{
							ContentFunc: func() string { return header().Title },
							MaxLines:    1,
							Style:       core.Style{FontWeight: ui.Semibold, TextOverflow: core.EllipsizeTail, FlexShrink: core.Shrink(1)},
							StyleFunc: func() core.Style {
								return w.textStyle(labelSize).Merge(core.Style{Color: role(cx, "strong")()})
							},
						},
						core.Show{
							When: func() bool { return typeLabel() != "" },
							Then: func(cx *core.Scope) core.Node {
								return core.Text{
									ContentFunc: typeLabel,
									MaxLines:    1,
									Style:       core.Style{FontSize: tinySize, FlexShrink: core.NoShrink},
									StyleFunc: func() core.Style {
										return core.Style{Color: role(cx, "textMuted")()}
									},
								}
							},
						},
					},
				}
			},
			RenderCell: func(cx *core.Scope, cell func() datatable.Cell) core.Node {
				cellData := func() (pluginapi.ViewTableCell, string) {
					c := cell()
					t := tableGet()
					vc, _ := pluginTableCellAt(t, c.Row, c.Column)
					align := ""
					if c.Column >= 0 && c.Column < len(t.Columns) {
						align = t.Columns[c.Column].Align
					}
					return vc, align
				}
				return core.View{
					Style: row.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), Height: core.Pct(100), MinWidth: core.Pt(0), Padding: core.Symmetric(0, 8)}),
					StyleFunc: func() core.Style {
						vc, align := cellData()
						p := cx.Palette()
						s := core.Style{JustifyContent: pluginTableJustify(align)}
						switch strings.ToLower(strings.TrimSpace(vc.State)) {
						case pluginapi.TableCellStateModified:
							s.Background = p.Warning.Faded(0.14)
						case pluginapi.TableCellStateInserted:
							s.Background = p.Success.Faded(0.14)
						case pluginapi.TableCellStateDeleted:
							s.Background = p.Danger.Faded(0.14)
						case pluginapi.TableCellStateError:
							s.Background = p.Danger.Faded(0.20)
							s.BorderWidth = 1
							s.BorderColor = p.Danger.Faded(0.55)
						}
						return s
					},
					Children: []core.Node{
						core.Text{
							ContentFunc: func() string {
								vc, _ := cellData()
								if vc.IsNull {
									return "NULL"
								}
								return vc.Value
							},
							MaxLines: 1,
							Style:    core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail},
							StyleFunc: func() core.Style {
								vc, align := cellData()
								p := cx.Palette()
								s := w.textStyle(labelSize).Merge(core.Style{
									TextAlign: pluginTableTextAlign(align),
									Color:     p.Text,
								})
								if vc.IsNull {
									s.FontStyle = core.FontStyleItalic
									s.Color = role(cx, "textMuted")()
								}
								switch strings.ToLower(strings.TrimSpace(vc.State)) {
								case pluginapi.TableCellStateDeleted:
									s.TextDecoration = core.TextDecorationLineThrough
									s.Color = role(cx, "textMuted")()
								case pluginapi.TableCellStateError:
									s.Color = p.Danger
								}
								return s
							},
						},
					},
				}
			},
			StylesFunc: pluginDataTableStyles(cx),
			StyleFunc: func() core.Style {
				p := cx.Palette()
				return core.Style{
					FlexGrow:    1,
					FlexShrink:  core.Shrink(1),
					MinHeight:   core.Pt(0),
					Background:  p.Surface,
					Color:       p.Text,
					BorderWidth: 1,
					BorderColor: role(cx, "line")(),
				}
			},
			OnSortChange: func(next datatable.Sort) {
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:     trimmedID,
					EventType:  pluginapi.ViewEventSort,
					ColumnKey:  next.Key,
					Descending: next.Descending,
				})
			},
			OnRowPress: func(p datatable.Press) {
				lastPressed = datatable.Selection{Row: p.Row, Column: p.Column}
			},
			OnSelectionChange: func(sel datatable.Selection) {
				if sel.Row < 0 && sel.Column < 0 {
					return
				}
				var rPtr, cPtr *int
				var rows []int
				if sel.Row >= 0 {
					rPtr = pluginIntPtr(sel.Row)
					rows = []int{sel.Row}
				}
				if sel.Column >= 0 {
					cPtr = pluginIntPtr(sel.Column)
				}
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:       trimmedID,
					EventType:    pluginapi.ViewEventSelect,
					Row:          rPtr,
					Column:       cPtr,
					SelectedRows: rows,
				})
			},
			OnSelectedRowsChange: func(rows []int) {
				var rPtr *int
				if len(rows) > 0 {
					rPtr = pluginIntPtr(rows[0])
				}
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:       trimmedID,
					EventType:    pluginapi.ViewEventSelect,
					Row:          rPtr,
					SelectedRows: slices.Clone(rows),
				})
			},
			OnDoublePress: func(row, col int) {
				if row < 0 {
					return
				}
				var cPtr *int
				if col >= 0 {
					cPtr = pluginIntPtr(col)
				}
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:    trimmedID,
					EventType: pluginapi.ViewEventActivate,
					Row:       pluginIntPtr(row),
					Column:    cPtr,
				})
				startEditCell(row, col)
			},
			OnContextMenu: func(cm datatable.ContextMenu) {
				if surface == nil || surface.closed {
					tableRef.ClearMenuTarget()
					return
				}
				t := tableGetUntracked()
				if len(t.ContextMenu) == 0 || popupHost == nil {
					tableRef.ClearMenuTarget()
					return
				}
				var rPtr, cPtr *int
				if cm.Row >= 0 {
					rPtr = pluginIntPtr(cm.Row)
				}
				if cm.Column >= 0 {
					cPtr = pluginIntPtr(cm.Column)
				}
				var selectedRows []int
				if t.MultiSelect {
					selectedRows = slices.Clone(tableRef.SelectedRows())
				}
				if len(selectedRows) == 0 && cm.Row >= 0 {
					selectedRows = []int{cm.Row}
				}
				menuItems := buildPluginContextMenuItems(t.ContextMenu, func(mi pluginapi.ViewMenuItem) {
					tableRef.ClearMenuTarget()
					w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
						NodeID:       trimmedID,
						MenuItemID:   mi.ID,
						EventType:    pluginapi.ViewEventContextMenu,
						Row:          rPtr,
						Column:       cPtr,
						SelectedRows: selectedRows,
					})
				})
				openPluginPopupMenu(popupHost, menuItems, cm.At, func() {
					tableRef.ClearMenuTarget()
					tableRef.Focus()
				})
			},
			OnLoadMore: func() {
				w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
					NodeID:    trimmedID,
					EventType: pluginapi.ViewEventLoadMore,
				})
			},
		}
	})

	wrapStyle := core.Style{Height: core.Pt(260), MinHeight: core.Pt(140), AlignSelf: core.AlignStretch, Overflow: core.Hidden}
	if inFill {
		wrapStyle = fill.Merge(core.Style{MinHeight: core.Pt(120), Overflow: core.Hidden})
	}

	return core.View{
		TestID:     testID + ".container",
		Style:      wrapStyle,
		OnFocusIn:  func() { tableFocused.Set(true) },
		OnFocusOut: func() { tableFocused.Set(false) },
		Children: []core.Node{
			editBar,
			gridNode,
			core.Show{
				When: func() bool { return tableFocused.Get() && editingCell.Get() == nil },
				Then: func(cx *core.Scope) core.Node {
					cx.OnKeyWith("mod+c", core.KeyOptions{When: core.KeyNotEditing}, func() {
						tableRef.Copy()
						rPtr, cPtr, rows := currentSelectionMeta()
						w.dispatchPluginSurfaceEvent(surface, pluginapi.ViewEvent{
							NodeID:       trimmedID,
							EventType:    pluginapi.ViewEventCopy,
							Row:          rPtr,
							Column:       cPtr,
							SelectedRows: rows,
						})
					})
					cx.OnKeyWith("f2", core.KeyOptions{When: core.KeyNotEditing}, func() {
						sel := tableRef.Selection()
						r, c := sel.Row, sel.Column
						if r < 0 || c < 0 {
							r, c = lastPressed.Row, lastPressed.Column
						}
						if r >= 0 && c >= 0 {
							startEditCell(r, c)
						}
					})
					return core.Group{}
				},
			},
		},
	}
}
