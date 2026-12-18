---
name: NativeIDEA
description: Native desktop IDE built with NSGo and a Go project backend.
colors:
  workbench-blue: "#3871e1"
  link-blue: "#2f5eb9"
  frame-grey: "#e9eaee"
  island-white: "#ffffff"
  raised-paper: "#f7f8f9"
  ink: "#000000"
  ink-secondary: "#5f6269"
  ink-muted: "#6c707e"
  ink-faint: "#9fa2a8"
  hairline: "#e9eaee"
  control-edge: "#d1d3d9"
  selection-wash: "#d0dffe"
  tab-wash: "#e3ebfe"
  danger: "#c54e58"
  warning: "#a56906"
  success: "#338555"
  frame-grey-dark: "#26282c"
  island-dark: "#191a1c"
  ink-dark: "#d1d3d9"
  ink-strong-dark: "#dfe1e5"
  ink-muted-dark: "#8c8f95"
  control-edge-dark: "#40434a"
  selection-wash-dark: "#2a4371"
typography:
  title:
    fontFamily: "Inter"
    fontSize: "13pt"
    fontWeight: 600
    lineHeight: 1.4
  body:
    fontFamily: "Inter"
    fontSize: "13pt"
    fontWeight: 400
    lineHeight: 1.4
  label:
    fontFamily: "Inter"
    fontSize: "12pt"
    fontWeight: 400
    lineHeight: 1.4
  label-tiny:
    fontFamily: "Inter"
    fontSize: "11pt"
    fontWeight: 400
    lineHeight: 1.4
  input-large:
    fontFamily: "Inter"
    fontSize: "15pt"
    fontWeight: 400
  code:
    fontFamily: "JetBrains Mono"
    fontSize: "13pt"
    fontWeight: 400
    lineHeight: "22pt"
    fontFeature: {liga: 0}
rounded:
  small: "4pt"
  control: "4pt"
  row: "4pt"
  selection: "5pt"
  tab: "6pt"
  toolbar-button: "6pt"
  tooltip: "6pt"
  popup: "8pt"
  island: "10pt"
  popup-large: "10pt"
  dialog: "10pt"
spacing:
  space-0-5: "2pt"
  space-1: "4pt"
  space-1-5: "6pt"
  space-2: "8pt"
  space-3: "12pt"
  space-4: "16pt"
components:
  button-primary:
    backgroundColor: "{colors.workbench-blue}"
    textColor: "{colors.island-white}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    padding: {vertical: 0, horizontal: 16pt}
    height: "28pt"
  button-secondary:
    backgroundColor: "{colors.island-white}"
    textColor: "{colors.ink}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    padding: {vertical: 0, horizontal: 16pt}
    height: "28pt"
  button-ghost:
    textColor: "{colors.ink-secondary}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    padding: {vertical: 0, horizontal: 8pt}
    height: "28pt"
  icon-button:
    textColor: "{colors.ink-muted}"
    rounded: "{rounded.toolbar-button}"
    size: "24pt"
  icon-button-selected:
    backgroundColor: "{colors.selection-wash}"
    textColor: "{colors.ink}"
    rounded: "{rounded.toolbar-button}"
    size: "24pt"
  input:
    backgroundColor: "{colors.island-white}"
    textColor: "{colors.ink}"
    typography: "{typography.body}"
    rounded: "{rounded.control}"
    padding: {vertical: 0, horizontal: 8pt}
    height: "28pt"
  chip:
    textColor: "{colors.ink-secondary}"
    typography: "{typography.label}"
    rounded: "{rounded.toolbar-button}"
    padding: {vertical: 0, horizontal: 6pt}
    height: "22pt"
  tooltip:
    backgroundColor: "{colors.island-white}"
    textColor: "{colors.ink}"
    typography: "{typography.body}"
    rounded: "{rounded.tooltip}"
    padding: {vertical: 6pt, horizontal: 10pt}
  list-row-selected:
    backgroundColor: "{colors.selection-wash}"
    textColor: "{colors.ink}"
    rounded: "{rounded.row}"
    height: "24pt"
---

# NativeIDEA Design System

## Overview

**The Quiet Workbench**

Code, trees, logs and diffs are the work. Keep the surrounding controls quiet so a developer can read a long file, follow a debugger session or review an agent's changes in the same window.

This is the design contract for every NativeIDEA surface and contribution. NSGo renders the interface from Go. NativeIDEA's Go backend supplies project data and operations. Welcome, the editor, tool windows, settings and contributed views all use the same visual and interaction rules. [Product](PRODUCT.md)

The visual reference is the JetBrains new UI in its **Islands** form. Values correspond to the Islands Light and Dark themes and editor schemes at 100% zoom. All lengths in this document, including the frontmatter, are NSGo logical points at default scale. Use `core.Pt` for a fixed layout dimension and let the host map points to display pixels. A reference theme's Swing arc is a diameter, so an arc of 8 maps to a 4 pt corner radius.

Follow the reference for focus, selection, drag and drop, docking and dialog dismissal as well as layout. Treat a difference that changes a familiar IDEA interaction as a workbench defect.

Every docked panel sits on a grey frame as a rounded island with 10 pt corners and 6 pt gaps. The tonal step gives the layout its depth. Default UI text is 13 pt, rows are 24 pt and controls are 28 pt. Compact density adjusts these metrics together.

The appearance contract covers Islands Light (the default), Islands Dark, High Contrast, Solarized Light and Solarized Dark, plus the option to follow system appearance. It accommodates an accent override, distinct editor and tool-window surfaces, a background image, contrast scrollbars, red–green colour adjustments and imported IntelliJ or plugin themes. Treat these as requirements for contributions as the product gains each capability.

Reserve the accent for interaction and use semantic colour for content. Toolbar controls are unframed at rest. Fields and secondary buttons have hairline edges. State changes are brief. The project identity wash is the decorative exception on the frame.

### Named Rules

**Shared design tokens.** When a metric or interaction is unspecified, follow the Islands control tokens at the same density and focus state and record the value in the shared Go theme.

**Key characteristics**

- Islands metrics and behaviour follow IntelliJ's theme keys.
- Grey frame, rounded content islands, tonal layering only.
- A single accent (Workbench Blue) for primary actions, focus, selection and the active tool window.
- High density on a 4 pt grid. Compact mode is a first-class variant.
- Toolbar buttons and chips gain a visible background on hover.
- Semantic colour (status, VCS, diff, syntax) carries meaning and is never decoration.
- Built-in and contributed tools consume the same named colour roles, typography and metrics. Install the shared `core.Theme` with `cx.SetTheme`. Read the active `core.Palette` in reactive style functions so a theme change updates mounted controls. [Native theme and metrics](internal/workbench/islands.go)

## Colors

A near-neutral grey ramp supports one blue interaction accent. The frontmatter records the reference values in Islands Light and the named Dark counterparts. High Contrast, Solarized, imported themes and plugin themes supply values for the same roles. In Go, use standard palette fields for common roles and named palette entries for additional Islands roles.

### Project colour

A stable project colour and initials identify the same workspace in Welcome and the titlebar. A 22% radial tint extends 600 × 300 pt from the project widget along the top-left frame. Keep the editor and tool-window islands opaque so the wash stays on the frame.

### Primary

- **Workbench Blue** fills the primary button and marks keyboard focus and search emphasis. Components use the palette's accent or its derived role so the user's accent preference carries through.
- **Link Blue** distinguishes inline links. Its default is `#2f5eb9` in Light and `#71a1fe` in Dark.

### Neutral

| Reference role | Islands Light | Islands Dark | NSGo use |
| --- | --- | --- | --- |
| Frame Grey | `#e9eaee` | `#26282c` | `Palette.Background` behind islands, stripes and the status bar |
| Island White | `#ffffff` | `#191a1c` | `Palette.Surface` for editors and docked tools |
| Raised Paper | `#f7f8f9` | `#212326` | The raised surface for the Welcome sidebar, dialogs and inline popups |
| Ink / strong ink | `#000000` / `#000000` | `#d1d3d9` / `#dfe1e5` | Body text and emphasized names |
| Secondary / muted / faint ink | `#5f6269` / `#6c707e` / `#9fa2a8` | `#9fa2a8` / `#8c8f95` / `#5f6269` | Metadata, icons and placeholders, then disabled text |
| Hairline / Control Edge | `#e9eaee` / `#d1d3d9` | `#26282c` / `#40434a` | Internal divider / 1 pt inset edge around fields and secondary buttons |
| Selection Wash / inactive row | `#d0dffe` / `#e9eaee` | `#2a4371` / `#33353b` | Selected tree or list row with and without focus |
| Selected tab fill / edge | `#e3ebfe` / `#a7c5ff` | `#233558` / `#2e4d89` | Selected tab in the focused editor group |
| Inactive selected tab fill / edge | `#e9eaee` / `#d1d3d9` | `#26282c` / `#40434a` | Selected tab in an unfocused group |

The editor uses separate colours for its text surface, gutter, current line, line numbers, caret, indentation guides, matching brackets and search results. The Islands Dark text surface uses `#323438` beside the `#191a1c` gutter. Focused text selections use `#a6d2ff` in Islands Light and `#214283` in Islands Dark. Moving focus away uses `#c9e3ff` and `#1d3460` respectively. Each built-in scheme supplies its own values for these roles.

| Appearance | Frame | Editor and tool surfaces | Primary fill | Ink on primary fill |
| --- | --- | --- | --- | --- |
| High Contrast | `#1a1b1e` | `#000000` | `#8fb3ff` | `#000000` |
| Solarized Light | `#eee8d5` | `#fdf6e3` | `#268bd2` | `#002b36` |
| Solarized Dark | `#073642` | `#002b36` | `#268bd2` | `#002b36` |

Follow System selects the Islands palette for the current OS appearance and updates the open window when the OS changes.

### Functional vocabularies

- **Status.** Danger, warning, success and information each have a foreground, feedback surface and edge. Pair the colour with an icon, text or line marker for diagnostics, failed tests and task status.
- **VCS and diff.** File-status roles identify changes in trees and tabs. Gutter marks, diff fills and overview marks identify the corresponding edits at different scales.
- **Syntax.** The editor colour scheme owns keyword, string, number, comment, function and other language roles. Imported schemes and plugins use these roles. Selection, search matches and diagnostics must remain legible over syntax colours.

### Named Rules

**The One Accent Rule.** Workbench Blue is the default interaction accent. Other hues identify a project or carry a specific status, VCS, diff, syntax or chart meaning.

**The Token Only Rule.** Give each new colour a semantic role and a value in every supported scheme. Define it in the shared Go palette, document its meaning here and read it through the current NSGo scope. Style bindings must update the mounted editor, including its current selection and undo history, when appearance changes.

## Typography

Use Inter Variable or Inter for the interface, with the platform sans-serif and its script fallbacks. Use JetBrains Mono for code, with the platform monospace face (Menlo on macOS) as fallback. Use the system UI font for key glyphs such as ⌘⇧⌥⌃↵ so shortcuts read like native menu items. Use weight and ink colour to establish hierarchy.

### Hierarchy

| Role | Default | Surfaces |
| --- | --- | --- |
| Title | 13 pt, weight 600, line height 1.4 | Tool-window, section and dialog titles and emphasized names |
| Body | 13 pt, weight 400, line height 1.4 | Menus, file names, tree and list rows, buttons and body text |
| Label | 12 pt, weight 400 | Secondary metadata, chips, status bar items, table cells and hints |
| Label Tiny | 11 pt, weight 400 | Stripe labels, counters and badges |
| Input Large | 15 pt, weight 400 | Search Everywhere and other prominent query fields |
| Code | 13 pt, weight 400, 22 pt line height | Editor, console, terminal and monospace previews |

Code ligatures are off by default. Editor font size, regular and bold weights, and ligature preferences belong to the editor scheme. Give Chinese text and input-method composition the same space and platform fallback as ordinary text.

### Named Rules

**The Flat Scale Rule.** Workbench chrome uses 11, 12, 13 and 15 pt. Emphasize names with weight 600 or stronger ink. The Welcome landing title has its own 18 pt role.

**The User Owns Size Rule.** Centralize UI and editor size roles. Honour native text scaling and user font preferences, including the compact mode's 1 pt reduction for chrome.

## Layout

The project window has a draggable 40 pt titlebar, a central editor island, surrounding docked tools, edge stripes and a 30 pt status bar. Reserve the host window-control area in the titlebar. Show the project badge and short name there. Place project-relative breadcrumbs and metadata for the focused document on the status bar. The bar sits directly on the frame. The Project tool window starts at 240 pt at normal widths. Use 6 pt gaps between islands, 10 pt corners and a 6 pt horizontal inset on trees.

Spacing follows a 4 pt grid with 2, 4, 6, 8, 12 and 16 pt steps. Use the same density for editors, terminal sessions, debugger and database tables, HTTP results, Git and agent review surfaces.

| Element | Default | Compact |
| --- | --- | --- |
| Titlebar and tool-window headers | 40 pt | 32 pt |
| Tab bar / editor tab | 40 / 28 pt | 32 / 24 pt |
| Status bar | 30 pt | 24 pt |
| Tree and list rows | 24 pt | 22 pt |
| Standard fields and buttons | 28 pt | 24 pt |
| Icon-only stripe button | 30 pt | 24 pt |
| Gap between islands / tree inset | 6 / 6 pt | 4 / 4 pt |
| Island corner radius | 10 pt | 8 pt |

Small controls use 24 or 20 pt at regular density. Each island owns its scrollable content. Keep the titlebar, tool headers, tab strips and status bar stationary when scrolling a file or result list. Position lightweight chooser dialogs about 10% of the window height from the top. Centre message dialogs within 24 pt side margins. Long reading surfaces such as agent conversations cap their content width at 900 pt inside the island.

**Editor.** Inset the top tabs 4 pt from the island edge. Put Split Right and Tab Actions at the trailing edge with 20 pt buttons and a 2 pt gap. The overflow button opens the same menu as the tab's context menu, aligned to the button's right edge. Reserve the line-number and marker columns on the left of the text. Show the inspection summary in the upper-right corner and the horizontal scrollbar at the bottom when a line overflows. Go declaration usage hints occupy a 16 pt row above the declaration and open the Find tool window. The status bar displays the language-service status, caret, line ending, encoding, indentation and file access.

**Welcome.** Use a minimal draggable titlebar, a 240 pt raised sidebar and an island-coloured content area. At window widths of 560 pt or less, narrow the sidebar to 160 pt and hide its tagline. Place the 40 pt application mark, name and version above the 34 pt Projects, Customize and Plugins rows. Place Manage at the bottom of the sidebar.

Centre the empty-project landing with an 18 pt title. Give each action a 104 pt slot and a 48 pt icon surface. Use 24 pt column gaps and wrap the slots as the content narrows. The recent-project header has 24 pt action buttons. Display their text when the content width exceeds 740 pt. Use 32 pt avatars and 18 pt text lines for the name, path and branch. Desaturate the avatar for an unavailable project. Customize aligns its controls in a column after 96 pt labels, with 28 pt fields and 24 pt gaps between sections.

**New Project.** Slide in an 860 × 602 pt dialog with a resizable generator list taking one quarter of the body. Group generators by language and keep their search field above the scrolling list. Focus the name field and select Empty Project on opening. The form shows the destination below Location, the Git option and the selected generator's fields. Keep Cancel and Create in the footer. Stack the list above the form below 580 pt of content width.

**Settings.** Open one native Settings window per workbench by default, centred over its parent. Start at 980 × 720 pt on a display with room for it. Focus the search field and open Appearance on the first visit. Opening Settings again focuses the existing window. The Appearance preference for a separate window controls the next opening. Both presentations share the same settings pages and draft.

The Appearance & Behavior › Scopes page uses the same 980 × 720 pt Settings frame. Keep the ordered scope list in a bordered pane with a compact add, remove, move-up and move-down toolbar. Show the selected scope's Name and monospace Pattern fields beside the list, and show the empty state inside the pane when no scopes exist. At narrow content widths, stack the detail below the list. Keep validation inline and report the pattern error at its one-based UTF-16 column. The Global and This project selector follows the File Colors page and does not itself make the draft dirty.

The Editor › Color Scheme page keeps the scheme selector and import action together in a compact form row. Use the same Settings frame, breadcrumb hierarchy, field height and popup placement as the other editor pages. The Color Scheme section exposes General, Language Defaults and one page for each supported language. An imported scheme's text-attribute controls follow the compact Settings form rhythm. Group scope and attribute pickers before foreground, background, effect and error-stripe colour wells, then font-style and effect toggles. Keep the live preview below the controls and render the selected scope with the active scheme styles. The Restore Defaults action sits with the text-attribute heading and is disabled until the selected imported scheme differs from its imported values. Applying a built-in or imported scheme updates the editor preview and leaves the surrounding Islands interface palette unchanged. Language-scoped attributes take precedence over their general attribute for the matching editor language.

## Elevation & Depth

Static layout is flat and layered by tone. In Light, white islands sit on the grey frame. In Dark, the island is darker than the frame. Shadows represent surfaces that float above the workbench, including popups, menus, dialogs, tooltips, balloons, undocked tools and drag previews.

### Shadow Vocabulary

- **Popup.** In Light, use a 6 pt vertical offset, 20 pt blur and 12% black for a menu, completion list or floating editor toolbar.
- **Dialog.** A hairline ring and two soft shadows give an in-window dialog the depth of a separate window.
- **Tooltip and balloon.** Use the small shadow for hover help and the medium shadow for notifications.

### Named Rules

**The Flat at Rest Rule.** Separate docked panels and controls by surface tone or a hairline. Reserve shadows for temporary floating surfaces.

## Shapes

Corner radii follow the size of the surface. Buttons, fields, combos, rows and small icon buttons use 4 pt. Selection highlights use 5 pt. Toolbar buttons, chips, tabs and tooltips use 6 pt. Popups use 8–10 pt and islands and dialogs use 10 pt. Compact mode reduces island corners to 8 pt and combo corners to 2 pt. Draw 1 pt control edges and focus rings with NSGo style properties that preserve the control's measured bounds. Keep circular shapes for system window buttons and status dots.

## Components

Build on NSGo's Go primitives for button semantics, input, focus, menus, lists, trees, tabs and the code editor. Share the Islands styling across built-in and contributed features. Use native window management, system file panels, menu shortcuts and platform input methods. Take visible strings and accessibility labels from the English and Simplified Chinese catalogs.

### Buttons

- **Shape.** Use a 4 pt radius, a minimum width of 72 pt, a height of 28 pt and 16 pt horizontal padding. The small button is 24 pt tall with 10 pt horizontal padding.
- **Primary.** Fill with the scheme's accent and use its on-accent ink. Islands uses Workbench Blue with white text. On hover, mix the accent toward strong ink. Use this treatment for one default action per dialog.
- **Secondary.** Use the island fill and a 1 pt inset Control Edge. Darken the fill by about 6% on hover.
- **Ghost.** Use secondary ink, an unframed surface and 8 pt horizontal padding. Hover shows the toolbar wash and strong ink. Pressing deepens the wash.
- **Focus and disabled states.** Draw a 2 pt accent outline, 1 pt outside a keyboard-focused button. Disabled buttons have a transparent fill, faint text and a hairline edge. Expose disabled state through NSGo accessibility.
- **Motion.** Background, ink and edge changes take 80 ms. Apply state immediately when the OS requests reduced motion. Keep a distinct border in high contrast.

### Icon Buttons (toolbar actions)

- Use a 20, 24 or 28 pt square target and 6 pt corners, reduced to 4 pt at 20 pt. Use muted ink at rest.
- Apply hover and pressed washes across the full hit target. Hover changes the glyph to strong ink.
- A toggled-on button shows Selection Wash. Expose its checked or selected state through the NSGo control. Draw keyboard focus 2 pt inside the target.
- Danger and accent variants recolour the icon. Give every icon-only action a localized accessible name and tooltip.
- Use the bundled icon assets for file types, symbols, actions and tool windows. Preserve coloured assets and their dark variants. Monochrome glyphs use the surrounding text colour. Prefer the 20 pt variant for stripe icons where the catalog provides one. [Native icon catalog](internal/icons/catalog.go) · [Asset licences](resources/licenses/nativeidea/ICONS)

### Chips

- **Style.** Project and branch chips are 22 pt tall with 6 pt corners. Use 12 pt secondary ink, a muted icon and an unframed surface.
- **State.** A chip that opens a picker gains the toolbar hover wash. Read-only metadata keeps its resting appearance under the pointer.

### Inputs / Fields

- **Style.** Use an island fill, a 1 pt inset Control Edge, 4 pt corners, 8 pt horizontal padding and a 28 pt height. Use faint ink for placeholders.
- **Focus.** Colour the frame Workbench Blue and add a 1 pt outer ring. Reserve space so text and neighbouring controls stay aligned.
- **Error and disabled states.** Use a doubled danger edge and explanatory text for errors. Disabled fields have a transparent fill, faint text and a hairline edge.
- Give search fields a muted leading icon and monospace fields the code font. While the native input method is composing, deliver its editing keys to the focused field or editor.

### Lists and Trees

- Use 24 pt rows, or 22 pt at compact density, with a 4–5 pt rounded selection inset from the island edges. Align disclosure controls, type icons and file names by depth.
- The focused selection uses Selection Wash. When focus moves to another pane, the selected row uses the neutral inactive colour. Hover uses a faint wash. Search matches have their own background role.
- Arrow keys traverse the tree and expand or collapse branches. Enter activates an item. Expose the selected item, its level and its expanded state through the native accessibility tree.

### Popups, Menus and Dialogs

- **Popups and menus.** Render menus and submenus inside the window with NSGo components. Use the popup surface and shadow, a 1 pt frame and 10 pt corners for a large popup. A tooltip has 6 pt corners, 6 pt vertical and 10 pt horizontal padding, a white or dark-grey theme surface and the tooltip shadow.
- **Dialogs.** Use 10 pt corners and the dialog shadow. Use Raised Paper for forms and the dialog surface for messages. In Islands Dark, the dialog surface matches the island. Desktop dialogs appear at their intended position, with centred placement for messages and the documented offset for choosers. An in-window modal blocks workbench input and keeps the underlying frame at normal brightness. Place footer actions at the trailing edge. On macOS, place Cancel before the default action. On dismissal, restore focus to the invoker. The host draws system file panels and system alerts.
- **Search Everywhere and Find Action.** The search popup is up to 700 pt wide and starts about 9% down the window, below the titlebar. Its frame-coloured header identifies the scope. The Actions scope opens on recent actions, with a search hint on first use. A typed query with matches reserves room for ten rows within the window's available height. The “Include disabled actions” checkbox reveals unavailable commands and their prerequisites. Keep focus in the query as the arrow keys move the highlighted result. Show the localized name, menu context and shortcut. Enter runs the highlighted action. Escape dismisses the popup from a populated query. A composing input method receives these keys first.

### Tabs

- At regular density, fit 28 pt tabs in a 38 pt bar with 6 pt corners and 8 pt horizontal padding. Compact density uses 24 pt tabs in a 32 pt bar.
- Only the group holding focus accents its selected tab. Apply the neutral inactive fill and edge to the selection in another group. Keep the short file name, file type, modified state and close action legible.
- Opening or hiding a tool window leaves the editor buffer, selection and undo history intact. Returning focus restores the editor's caret.

### Tool Window Stripes (signature)

The default icon-only stripe has a 30 pt button, a 4 pt outer inset and a 6 pt inner gap for a total of 40 pt. Adjacent icons have a 10 pt gap and align with the titlebar rhythm. Compact uses a 24 pt button, a 4 pt outer inset, a 4 pt inner gap and 8 pt between buttons. Render stripe glyphs at 20 pt or 16 pt in compact mode. Leave 6 pt below the bottom group. An empty side leaves the normal island gap.

“Show Tool Window Names” applies to both stripes. Named buttons start at the top of the stripe, use a 56 pt default width and place the icon above the localized 11 pt label. Their minimum height is 44 pt at regular density and 40 pt in compact mode. Named buttons have a 4 pt vertical gap. Resizing an individual stripe shows names at widths of 44 to 96 pt. Narrower widths use icons. The appearance setting clears the per-side name overrides.

Clicking a stripe button shows or hides the tool window. The keymap and View menu focus an open tool, open a hidden tool and hide a tool that already owns keyboard focus. A visible tool window's stripe button uses the scheme's selected wash and emphasized icon and label. The focused icon follows the foreground role. A focus outline identifies the keyboard stop on the stripe. Hiding the focused tool returns focus to the editor.

Place Project and Commit in the upper left group, Structure and Bookmarks in the left split group, and Notifications in the upper right group. Place bottom-docked tools in the lower stripe groups. The More Tool Windows menu lists available tools without a stripe button in the order of their English titles, with localized labels. Align the menu's top edge to the button and open it toward the editor with a 4 pt gap. Its context menu moves the button to the opposite stripe. The tool's own context menu controls placement, removes the stripe button or switches name visibility.

## Do's and Don'ts

### Do

- Match IntelliJ IDEA's Islands metric and state for the same interaction. Record the reference key beside its Go definition, for example `Button.arc = 8` for a 4 pt radius.
- Take colours and metrics from the shared theme. Give each new role a value in all supported variants. Read palette roles in a reactive `StyleFunc` and use `core.Style.FocusVisible` for keyboard focus.
- Separate regions with the frame/island tonal step or a 1 pt hairline. Keep controls quiet at rest, give hover the full target and preserve the 2 pt accent focus outline.
- Check Light, Dark, compact density and high contrast for changes that touch colour or metrics. Use matching window sizes and focus states for visual comparisons. Exercise long paths, keyboard navigation, composition and both supported interface languages in an NSGo window. [Workbench verification](.agents/skills/verify/SKILL.md)
- Use 80 ms for fast state changes, 140 ms normally and 220 ms for slower transitions. Read `cx.Env().ReduceMotion()` when choosing whether to animate.
- Draw shared glyphs through `ui.Icon` or `core.Icon`, using NSGo's Lucide set and a semantic tint. Use the same glyph for an action in its menu, toolbar and tool window.

### Don't

- Avoid oversized cards, promotional whitespace, decorative illustrations and radii above 10 pt. The project wash belongs on the frame.
- Avoid a second interaction accent. Give additional hues a specific project, status, syntax, VCS, diff or chart meaning.
- Avoid bouncing controls, staggered entrances and looping decoration. Animate a spinner, loading shimmer or running indicator only while its task is active.
- Keep shadows off docked panels, rows and controls. Keep theme literals, one-off font sizes and feature-specific icon drawings out of component code.
- Exclude emoji from icons and decoration. Use translated action names and native accessibility roles for assistive technology.
