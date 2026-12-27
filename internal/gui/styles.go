package gui

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Geometry is in DIPs. Content widths are minima, not breakpoints tied to a
// particular window size or display scale.
const (
	sp4                   = 4
	letterPixel           = 2
	sp8                   = 8
	sp12                  = 12
	sp16                  = 16
	sp24                  = 24
	sp32                  = 32
	radiusField           = 6
	radiusButton          = 8
	radiusCard            = 12
	radiusLarge           = 16
	radiusPill            = 999
	fontCaption           = 12
	fontBody              = 13
	fontSection           = 15
	fontAction            = 16
	fontTitle             = 22
	fontMetric            = 24
	iconSmall             = 18
	iconMedium            = 32
	iconLarge             = 48
	rowHeight             = 52
	projectRowHeight      = 196
	stepHeight            = 28
	buttonHeight          = 36
	searchHeight          = 40
	launchHeight          = 48
	activityHeight        = 44
	projectMinWidth       = 300
	taskMinWidth          = 384
	progressHeight        = 6
	optionMarkWidth       = 14
	versionLabelMinWidth  = 132
	fieldMinWidth         = 160
	categoryMinWidth      = 140
	searchMinWidth        = 180
	projectFilterMinWidth = 220
	memoryFieldWidth      = 180
	dialogMaxWidth        = 480
	pageDuration          = 160 * time.Millisecond
	hoverDuration         = 120 * time.Millisecond
	progressDuration      = 200 * time.Millisecond
	rowDelay              = 20 * time.Millisecond
	staggerCount          = 8
)

// Semantic colors stay paired until paint. Retain MyGo's preferences for
// higher contrast, larger text and reduced motion in both appearance modes.
func pair(light, dark string) s.Color { return s.LightDark(s.Hex(light), s.Hex(dark)) }

var (
	bg            = pair("#F3F5F7", "#14171C")
	surface       = pair("#FFFFFF", "#1C2027")
	surface2      = pair("#EEF1F4", "#252A32")
	border        = pair("#E2E6EB", "#2D333C")
	ink           = pair("#161A1F", "#E9EDF2")
	text2         = pair("#5A6472", "#9AA4B1")
	text3         = pair("#8A94A2", "#6B7584")
	accent        = pair("#2BB673", "#3CCB84")
	accentHover   = pair("#24A065", "#4BE08A")
	accentPressed = pair("#178A55", "#2BB673")
	accentSoft    = tint(accent)
	info          = pair("#00ADD8", "#33C3E6")
	warn          = pair("#E8A23A", "#F0B457")
	danger        = pair("#E5484D", "#F2666A")

	// Bright brand colors mark progress and selection. Deeper tones keep
	// white button labels and colored text on tinted surfaces legible.
	onBrand      = s.Hex("#FFFFFF")
	brandFace    = pair("#14784F", "#12754C")
	brandHover   = pair("#106940", "#106940")
	brandPressed = pair("#0C5534", "#0C5534")
	brandInk     = pair("#10623F", "#69E3A1")
	letterGreen  = s.Hex("#9DF4C6")
	headerStart  = pair("#086347", "#103E37")
	headerEnd    = pair("#0D7565", "#135145")
	mist         = pair("#CDEEE8", "#123430")
	headerHover  = onBrand.Alpha(.12)
	infoInk      = pair("#005C76", "#74DEFA")
	warningInk   = pair("#7D4905", "#FFD18A")
	dangerInk    = pair("#A3222A", "#FF969A")
	legacyFabric = pair("#22685F", "#82DACA")
	fabric       = pair("#805F30", "#EBC184")
	forge        = pair("#395595", "#9BBDFF")
	cleanroom    = pair("#066866", "#76DDD0")
	neoForge     = pair("#914219", "#FFAC78")
	quilt        = pair("#794491", "#DCACFF")
)

func tint(color s.Color) s.Color {
	light, dark, _ := color.Pair()
	return s.LightDark(light.Alpha(.12), dark.Alpha(.16))
}

func launcherTheme(dark bool) *ui.Theme {
	t := ui.LightTheme()
	if dark {
		t = ui.DarkTheme()
	}
	t.Background, t.Surface = t.Resolve(bg), t.Resolve(surface)
	t.SurfaceHover, t.SurfacePressed = t.Resolve(surface2), t.Resolve(border)
	t.Border, t.Text, t.TextMuted = t.Resolve(border), t.Resolve(ink), t.Resolve(text2)
	t.Accent, t.AccentHover, t.AccentPressed = t.Resolve(accent), t.Resolve(accentHover), t.Resolve(accentPressed)
	t.AccentText, t.InactiveAccent = onBrand, s.Color{}
	t.Success, t.Warning, t.Danger = t.Accent, t.Resolve(warn), t.Resolve(danger)
	t.Focus, t.Selection = t.Accent, t.Resolve(accentSoft).Over(t.Surface)
	t.Radius, t.FontSize = radiusField, fontBody
	return t
}

func shadow(y, blur, alpha float32) s.BoxShadow {
	return s.BoxShadow{Y: y, Blur: blur, Color: s.LightDark(s.RGBA(0, 0, 0, alpha), s.Transparent)}
}

func square(size int) s.Attr { return s.Of(s.Width(size), s.Height(size), s.NoShrink(true)) }
func pill(fill, fg s.Color) s.Attr {
	return s.Of(s.Padding(sp4, sp8), s.Radius(radiusPill), s.Background(fill), s.TextColor(fg), s.FontSize(fontCaption), s.FontWeight(s.Medium), s.SingleLine(true))
}

// The active marker moves between download categories.
type categoryMark struct{}

var (
	doneMotion  = s.Of(s.Enter(s.Opacity(0), s.Scale(.85)), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: pageDuration, Ease: ui.EaseOut}, Pose: true, Opacity: true}))
	hoverMotion = ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: hoverDuration, Ease: ui.EaseOut}, Colors: true, Shadow: true, Pose: true})
	// Do not retain the outgoing page, even if navigation changes mid-flight.
	pageMotion  = s.Of(s.Enter(s.Opacity(0), s.Y(sp8)), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: pageDuration, Ease: ui.EaseOut}, Opacity: true, Pose: true}))
	panelMotion = s.Of(s.Enter(s.Collapse(true), s.Opacity(0)), s.Exit(s.Collapse(true), s.Opacity(0)), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: pageDuration, Ease: ui.EaseOut}, Height: true, Opacity: true}))

	strongStyle        = s.FontWeight(s.Semibold)
	pageTitleStyle     = s.Of(s.FontSize(fontTitle), s.FontWeight(s.Bold))
	cardTitleStyle     = s.Of(s.FontSize(fontSection), strongStyle)
	mutedStyle         = s.TextColor(s.Palette.TextMuted)
	captionStyle       = s.Of(s.FontSize(fontCaption), mutedStyle)
	flexStyle          = s.Of(s.MinWidth(0), s.Grow(1))
	lineStyle          = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(sp8))
	outlineStyle       = s.Of(s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	separator          = s.Rule{Width: 1, Color: s.Palette.Border}
	rootStyle          = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch), s.Background(s.Palette.Background))
	titleBarStyle      = s.Of(lineStyle, s.Height(launchHeight), s.NoShrink(true), ui.GradientFill(ui.LinearGradient{From: headerStart, To: headerEnd, Angle: 90}))
	titleWingStyle     = s.Of(flexStyle, s.Basis(0), s.Align(s.Center), s.Height(s.Fill))
	tabRowStyle        = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.Center), s.Gap(sp8))
	tabStyle           = s.Of(s.Radius(radiusPill), s.Gap(sp8), s.Padding(0, sp16), s.MinHeight(sp32), strongStyle, s.Pressed(s.Scale(.98)), hoverMotion)
	titleTabStyle      = s.Of(tabStyle, s.TextColor(onBrand), s.Hover(s.Background(headerHover)), s.Checked(s.Background(onBrand), s.TextColor(headerStart)))
	accountTabStyle    = s.Of(tabStyle, s.Padding(0, sp12), s.TextColor(brandInk), s.Hover(s.Background(accentSoft)), s.Checked(s.Background(brandFace), s.TextColor(onBrand)))
	workspaceStyle     = s.Of(s.Width(s.Fill), s.Grow(1), s.Basis(0), s.MinHeight(0), s.Align(s.Stretch), s.Overflow(s.Clip), ui.GradientFill(ui.LinearGradient{From: bg, To: mist, Angle: 55}))
	railMotion         = s.Of(s.Enter(s.X(-sp16), s.Opacity(0)), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: pageDuration, Ease: ui.EaseOut}, Pose: true, Opacity: true}))
	sidebarWrapStyle   = s.Of(s.Width(164), s.Height(s.Fill), s.NoShrink(true), s.Background(s.Palette.Surface), s.BorderWidth(0, 1, 0, 0), s.BorderColor(s.Palette.Border))
	launchSidebarStyle = s.Of(sidebarWrapStyle, s.Width(s.Percent(27)), s.MinWidth(224), s.MaxWidth(320), s.Padding(sp16), s.Gap(sp12), s.Align(s.Stretch))
	profileStyle       = s.Of(s.Grow(1), s.MinHeight(0), s.Justify(s.Center), s.Align(s.Center))
	profileBodyStyle   = s.Of(s.Width(s.Fill), s.Align(s.Center), s.Gap(sp12))
	profileToolsStyle  = s.Of(s.Align(s.Center), s.Gap(sp4), s.Padding(0, sp4), s.Background(accentSoft), s.Radius(radiusButton),
		s.Enter(s.Opacity(0), s.Y(-sp4)), s.Exit(s.Opacity(0), s.Y(-sp4)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: hoverDuration, Ease: ui.EaseOut}, Pose: true, Opacity: true}))
	profileToolStyle = s.Of(square(sp32), s.Justify(s.Center), s.Align(s.Center), s.Radius(radiusField), s.TextColor(brandInk),
		s.Hover(s.Background(accentSoft)), s.Pressed(s.Scale(.98)), hoverMotion)
	// MyGo positions the tip above its anchor. Move it below the 32 DIP
	// tool by its own height and the two 6 DIP gaps to leave the name clear.
	profileTipStyle    = s.Of(cardSurfaceStyle, s.Padding(0, sp12), s.Height(stepHeight), s.Y(sp32+stepHeight+sp12), s.Radius(radiusButton), s.Justify(s.Center), s.TextColor(ink))
	profileDialogStyle = s.Of(s.Width(360), s.Radius(radiusLarge), s.Gap(sp12))
	profileAvatarStyle = s.Of(square(56), s.Radius(radiusButton), s.Shadow(shadow(2, 8, .12)), s.Hover(s.Y(-sp4)), hoverMotion)
	launchActionsStyle = s.Of(s.Width(s.Fill), s.Gap(sp8), s.NoShrink(true))
	launchToolStyle    = s.Of(flexStyle, s.Basis(0), s.Padding(sp8, sp4), s.Justify(s.Center), s.Align(s.Center))
	launchVersionStyle = s.Of(s.Width(s.Fill), s.TextAlign(s.Center), s.SingleLine(true), s.FontSize(fontCaption), s.FontWeight(s.Medium))
	playerFieldStyle   = s.Of(lineStyle, outlineStyle, s.Gap(0), s.Radius(radiusField), s.Background(surface), s.BorderColor(accent), s.FocusWithin(s.BorderColor(brandInk)), hoverMotion)
	playerNameStyle    = s.Of(flexStyle, s.Padding(sp4, sp8), s.MinHeight(sp32), s.FontSize(fontBody), s.Background(s.Transparent), s.BorderWidth(0), s.Hover(s.Background(s.Transparent)), s.Focused(s.Background(s.Transparent)))
	letteringStyle     = s.Of(s.Width(len(mineGoLetters[0])*letterPixel), s.Height(len(mineGoLetters)*letterPixel), s.NoShrink(true))
	letterDotStyle     = s.Of(square(2*letterPixel), s.Position(s.Absolute), s.Left(10*letterPixel), s.Top(0), s.Background(letterGreen))
	sidebarListStyle   = s.Of(s.Grow(1), s.Width(s.Fill), s.Padding(sp8), s.Gap(sp4), s.Background(s.Transparent))
	windowControlStyle = s.Of(s.Width(44), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.TextColor(onBrand), s.FontSize(fontTitle), s.Hover(s.Background(headerHover)), s.Pressed(s.Scale(.98)), hoverMotion)
	closeControlStyle  = s.Of(windowControlStyle, s.Hover(s.Background(s.Hex("#AD2939"))))
	navIconStyle       = s.Of(square(iconSmall), s.Position(s.Absolute), s.Left(sp16), s.Top((searchHeight-iconSmall)/2), mutedStyle, hoverMotion)
	navIndicatorStyle  = s.Of(s.Position(s.Absolute), s.Left(0), s.Width(3), s.Top(sp8), s.Bottom(sp8), s.Radius(radiusPill), s.Background(accent), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: pageDuration, Ease: ui.EaseOut}, Match: categoryMark{}}))
	navItemStyle       = s.Of(s.Height(searchHeight), s.FontWeight(s.Medium), s.Radius(radiusButton), s.Padding(0, sp12, 0, 44), s.Gap(sp4), s.Background(s.Transparent), s.TextColor(s.Palette.Text),
		s.Hover(s.Background(surface2)), s.Checked(s.Background(accentSoft), s.TextColor(brandInk), strongStyle), hoverMotion)
	sidebarFooterStyle = s.Of(s.Padding(sp12), s.Gap(sp8))
	accountTileStyle   = s.Of(lineStyle, s.Padding(sp12), s.Background(surface2), s.Radius(radiusCard))
	contentScrollStyle = s.Of(flexStyle, s.Height(s.Fill), s.MinHeight(0), s.Background(s.Transparent))
	pageContainerStyle = s.Of(s.Width(s.Fill), s.Padding(sp24), s.Gap(sp12))
	pageHeaderRowStyle = s.Of(lineStyle, s.Gap(sp12))

	cardSurfaceStyle = s.Of(outlineStyle, s.Background(s.Palette.Surface), s.Radius(radiusCard), s.Shadow(shadow(1, 2, .05), shadow(4, 16, .04)))
	cardStyle        = s.Of(cardSurfaceStyle, s.Width(s.Fill), s.Padding(sp16), s.Gap(sp12))
	liftStyle        = s.Of(s.Hover(s.Y(-1), s.BorderColor(accent), s.Shadow(shadow(1, 3, .08), shadow(4, 16, .09))), hoverMotion)
	listItemRowStyle = s.Of(lineStyle, s.MinHeight(rowHeight), s.Padding(sp4, sp12), s.Gap(sp12), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border),
		s.Hover(s.Background(surface2)), hoverMotion)
	listIconStyle = s.Of(square(iconMedium), s.Radius(radiusButton), s.Background(accentSoft), s.TextColor(brandInk), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip))

	buttonStyle = s.Of(outlineStyle, s.MinHeight(buttonHeight), s.Radius(radiusButton), s.Padding(sp8, sp12), s.Background(surface2), s.TextColor(s.Palette.Text),
		s.Hover(s.Background(border)), s.Pressed(s.Background(s.Palette.SurfacePressed), s.Scale(.98)), hoverMotion)
	primaryStyle = s.Of(buttonStyle, s.BorderWidth(0), strongStyle, s.Background(brandFace), s.TextColor(onBrand),
		s.Hover(s.Background(brandHover)), s.Pressed(s.Background(brandPressed)))
	ghostStyle = s.Of(buttonStyle, s.MinHeight(sp32), s.BorderWidth(0), s.Background(s.Transparent), s.TextColor(brandInk), s.Padding(sp4, sp8),
		s.Hover(s.Background(accentSoft)), s.Pressed(s.Background(border)))
	primaryLaunchBtnStyle = s.Of(primaryStyle, s.Width(s.Fill), s.Direction(s.Vertical), s.Align(s.Center), s.Justify(s.Center), s.MinHeight(launchHeight), s.Padding(sp8), s.Gap(sp4), s.FontSize(fontAction))
	inputStyle            = s.Of(s.MinHeight(buttonHeight), s.Radius(radiusField), s.Background(surface2), s.BorderColor(s.Palette.Border), s.FocusVisible(s.BorderColor(accent)), hoverMotion)
	settingInputStyle     = s.Of(inputStyle, s.Width(268))
	searchStyle           = s.Of(inputStyle, s.MinHeight(searchHeight), s.Radius(radiusButton))
	progressBarStyle      = s.Of(s.Width(s.Fill), s.Height(progressHeight), s.Radius(radiusPill), s.Background(surface2), s.Overflow(s.Clip))
	badgeSuccessStyle     = pill(accentSoft, brandInk)
	badgeAccentStyle      = pill(tint(info), infoInk)
	badgeDangerStyle      = pill(tint(danger), dangerInk)
	badgeWarningStyle     = pill(tint(warn), warningInk)
	badgeMutedStyle       = pill(surface2, text2)
	bannerStyle           = s.Of(s.Width(s.Fill), s.Padding(sp12, sp16), s.Radius(radiusButton), s.Gap(sp8))
	errorBannerStyle      = s.Of(bannerStyle, s.Background(tint(danger)))
	toastViewportStyle    = s.Of(s.Position(s.Absolute), s.Bottom(activityHeight+sp12), s.Right(sp16), s.Gap(sp8), s.Width(360))
	toastStyle            = s.Of(cardSurfaceStyle, s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(sp12), s.Padding(sp12, sp16), s.Shadow(shadow(4, 16, .16)))
	toastErrorStyle       = s.Of(toastStyle, s.BorderColor(danger))
	successBannerStyle    = s.Of(bannerStyle, s.Background(accentSoft))
	warningBannerStyle    = s.Of(bannerStyle, s.Background(tint(warn)), s.Align(s.Center))
	errorTextStyle        = s.TextColor(dangerInk)
	successTextStyle      = s.TextColor(brandInk)
	warningTextStyle      = s.TextColor(warningInk)

	selectTriggerStyle       = s.Of(lineStyle, inputStyle, outlineStyle, s.Padding(sp8, sp12), s.Justify(s.SpaceBetween), s.Hover(s.BorderColor(accent)))
	filterStyle              = s.Of(selectTriggerStyle, s.Radius(radiusPill))
	selectPopupStyle         = s.Of(cardSurfaceStyle, s.MinWidth(240), s.Padding(sp4), s.Gap(sp4), s.Radius(radiusButton), s.Shadow(shadow(4, 12, .16)))
	selectItemStyle          = s.Of(lineStyle, s.Padding(sp8, sp12), s.Radius(radiusField), s.Hover(s.Background(surface2)), s.Focused(s.Background(surface2)), s.Checked(s.Background(accentSoft), s.TextColor(brandInk)), hoverMotion)
	activityStyle            = s.Of(lineStyle, s.NoShrink(true), s.Height(activityHeight), s.Padding(0, sp16), s.Gap(sp12), s.BorderWidth(1, 0, 0, 0), s.BorderColor(border), s.Background(surface), s.Hover(s.Background(surface2)), s.Pressed(s.Background(border)), s.Enter(s.Y(sp8), s.Opacity(0)), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: pageDuration, Ease: ui.EaseOut}, Colors: true, Pose: true, Opacity: true}))
	activityTrackStyle       = s.Of(s.Width(s.Percent(30)), s.MaxWidth(360))
	activityValueStyle       = s.Of(s.Width(64), strongStyle, s.FontFeatures("tnum"), successTextStyle, s.TextAlign(s.End))
	taskManagerBodyStyle     = s.Of(s.Width(s.Fill), s.Align(s.Stretch), s.Gap(sp12), s.Wrap(true))
	taskMetricsStyle         = s.Of(s.Width(s.Fill), s.Columns(s.Tracks(s.Fr(1), s.Fr(1.4), s.Fr(1), s.Fr(1))), s.Gap(sp12))
	taskMetricBlockStyle     = s.Of(cardSurfaceStyle, s.MinWidth(0), s.Gap(sp4), s.Padding(sp12), s.Align(s.Center))
	taskMetricTitleStyle     = captionStyle
	taskMetricValueStyle     = s.Of(s.FontSize(fontMetric), s.FontWeight(s.Bold), s.FontFeatures("tnum"), s.SingleLine(true))
	taskCardStyle            = s.Of(cardStyle, s.Grow(1), s.Basis(s.Percent(48)), s.MinWidth(taskMinWidth), s.Gap(sp8), liftStyle)
	taskStepListStyle        = s.Width(s.Fill)
	taskStepRowStyle         = s.Of(lineStyle, s.MinHeight(stepHeight))
	taskStepStatusBaseStyle  = s.Of(s.Width(48), s.NoShrink(true), s.FontSize(fontCaption), strongStyle, s.FontFeatures("tnum"), s.SingleLine(true), s.TextAlign(s.Center))
	taskStepDoneStyle        = s.Of(taskStepStatusBaseStyle, successTextStyle)
	taskStepActiveStyle      = s.Of(taskStepStatusBaseStyle, s.TextColor(infoInk))
	taskStepQueuedStyle      = s.Of(taskStepStatusBaseStyle, mutedStyle)
	taskStepFailedStyle      = s.Of(taskStepStatusBaseStyle, errorTextStyle)
	taskStepLabelStyle       = s.Of(flexStyle, s.FontSize(fontBody))
	taskStepLabelActiveStyle = s.Of(taskStepLabelStyle, strongStyle)
	taskStepLabelMutedStyle  = s.Of(taskStepLabelStyle, mutedStyle)

	installHeaderCardStyle        = cardStyle
	installBackBtnStyle           = s.Of(ghostStyle, s.NoShrink(true))
	installBlockIconStyle         = square(iconMedium)
	loaderCardStyle               = s.Of(cardSurfaceStyle, s.Width(s.Fill), s.Overflow(s.Clip))
	loaderCardHeaderRowStyle      = s.Of(lineStyle, s.Padding(sp4, sp12, sp4, sp4))
	loaderCardTriggerStyle        = s.Of(flexStyle, s.Align(s.Center), s.Padding(sp12), s.Radius(radiusButton), s.Gap(sp12), s.Hover(s.Background(surface2)), hoverMotion)
	loaderCardNameStyle           = s.Of(cardTitleStyle, s.Width(88), s.NoShrink(true))
	loaderCardPanelStyle          = s.Of(s.Width(s.Fill), s.Padding(sp12, sp16, sp16, sp16), s.Gap(sp8), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border), panelMotion)
	loaderVersionScrollStyle      = s.Of(s.Width(s.Fill), s.MaxHeight(rowHeight*5))
	loaderVersionRowStyle         = listItemRowStyle
	loaderVersionRowSelectedStyle = s.Of(listItemRowStyle, s.Background(accentSoft))
	installActionRowStyle         = s.Of(s.Width(s.Fill), s.Justify(s.Center), s.Padding(sp8, 0, 0, 0))
	installAttributionStyle       = s.Of(s.Width(s.Fill), s.Justify(s.Center))
	avatarFrameStyle              = s.Of(square(iconMedium), s.Radius(radiusButton), s.Overflow(s.Clip))

	contentFieldStyle             = s.Of(s.Gap(sp4), s.MinWidth(124))
	contentFieldLabelStyle        = s.Of(captionStyle, s.FontWeight(s.Medium))
	contentVersionRowStyle        = s.Of(lineStyle, s.Gap(sp4))
	contentVersionDropBtnStyle    = s.Of(buttonStyle, s.MinHeight(searchHeight), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.FocusVisible(s.BorderColor(accent)))
	contentSelectPopupScrollStyle = s.Of(s.Width(s.Fill), s.MaxHeight(280))
	contentCategoryChildItemStyle = s.Of(selectItemStyle, s.Padding(sp8, sp12, sp8, sp24))
	contentRowCardStyle           = s.Of(cardStyle, s.MinWidth(0), s.Align(s.Start), liftStyle, s.FocusVisible(s.BorderColor(accent)))
	contentIconFrameStyle         = s.Of(square(iconLarge), s.Radius(radiusButton), s.Overflow(s.Clip), s.Align(s.Center), s.Justify(s.Center), s.Background(surface2))
	contentDetailIconFrameStyle   = s.Of(contentIconFrameStyle, square(56), s.Radius(radiusCard))
	contentTagBadgeStyle          = badgeMutedStyle
	contentMetaRowStyle           = s.Of(lineStyle, s.Wrap(true))
	sectionStyle                  = s.Of(s.Width(s.Fill), s.Gap(sp12))
	emptyIconStyle                = s.Of(square(iconLarge), s.TextColor(text3))
	contentStateCardStyle         = s.Of(cardStyle, s.Align(s.Center), s.Justify(s.Center), s.Padding(sp32, sp24), s.Gap(sp12))
	contentLoadMoreRowStyle       = s.Of(lineStyle, s.Justify(s.Center), s.Padding(sp8, 0))
	contentDetailHeaderStyle      = cardStyle
	contentFileGroupCardStyle     = loaderCardStyle
	contentFileRowStyle           = listItemRowStyle
)

func loaderBadge(name string) s.Attr {
	switch name {
	case "Legacy Fabric":
		return pill(tint(legacyFabric), legacyFabric)
	case "Fabric":
		return pill(tint(fabric), fabric)
	case "Forge":
		return pill(tint(forge), forge)
	case "Cleanroom":
		return pill(tint(cleanroom), cleanroom)
	case "NeoForge":
		return pill(tint(neoForge), neoForge)
	case "Quilt":
		return pill(tint(quilt), quilt)
	}
	return badgeSuccessStyle
}

func button[V ui.StringValue](label V) ui.Element { return ui.Button(label).Style(buttonStyle) }
func primary[V ui.StringValue](label V) ui.Element {
	return ui.PrimaryButton(label).Style(primaryStyle)
}
func ghost[V ui.StringValue](label V) ui.Element { return ui.Button(label).Style(ghostStyle) }

// Share one finite clock across a list. Recycled rows mounted after the
// first eight never start their own animations.
func staggerRows() func() s.Attr {
	const end = pageDuration + (staggerCount-1)*rowDelay
	clock := ui.Keyframes([]ui.Keyframe{{Value: 0}, {At: end, Value: 1, Ease: ui.Linear}})
	n := 0
	return func() s.Attr {
		if n >= staggerCount {
			return s.Attr{}
		}
		delay := time.Duration(n) * rowDelay
		n++
		return s.Opacity(func() float32 {
			t := (clock.Get()*float32(end) - float32(delay)) / float32(pageDuration)
			return min(1, max(0, t))
		})
	}
}

func loadingSkeleton(label string) {
	pulse := ui.Loop(1500*time.Millisecond, ui.Bounce(ui.EaseInOut))
	ui.Column().Style(cardStyle, s.Opacity(func() float32 { return .62 + .38*pulse.Get() })).Label(label).Children(func() {
		for i := range 3 {
			ui.Row().Style(lineStyle).Children(func() {
				ui.Box().Style(square(iconMedium), s.Radius(radiusButton), s.Background(surface2))
				ui.Column().Style(flexStyle, s.Gap(sp8)).Children(func() {
					ui.Box().Style(s.Width(s.Percent(float32(64-i*8))), s.Height(sp12), s.Radius(radiusField), s.Background(surface2))
					ui.Box().Style(s.Width(s.Percent(float32(88-i*8))), s.Height(sp8), s.Radius(radiusField), s.Background(surface2))
				})
			})
		}
	})
}

func emptyState(icon *ui.SVG, title, description, action string, click func()) {
	ui.Column().Style(contentStateCardStyle).Children(func() {
		ui.Icon(icon).Style(emptyIconStyle)
		ui.Text(title).Style(cardTitleStyle)
		ui.Text(description).Style(captionStyle, s.TextAlign(s.Center))
		primary(action).OnClick(click)
	})
}

func animatedProgress(fraction func() float64, label string) {
	ui.DynamicOn(func() bool { return fraction() < 0 }, func(unknown bool) {
		if unknown {
			phase := ui.Loop(1400*time.Millisecond, ui.Bounce(ui.EaseInOut))
			track := ui.Box().Role(ui.RoleProgress).Label(label).Style(progressBarStyle)
			size := track.Size()
			track.Children(func() {
				// Move only the painted segment, keeping layout off the frame loop.
				ui.Box().Style(s.Width(s.Percent(32)), s.Height(s.Fill), s.Radius(radiusPill), s.Background(accent),
					s.X(func() float32 { return .68 * size.Get().Width * phase.Get() }))
			})
			return
		}
		value := ui.AnimateTo(func() float32 { return min(1, max(0, float32(fraction()))) }, ui.Animation{Duration: progressDuration, Ease: ui.EaseOut})
		ui.ProgressBar(func() float64 { return float64(value.Get()) }).Style(progressBarStyle, s.TextColor(accent)).Label(label)
	})
}

// Flash only when an existing task finishes. Restoring a completed task
// or returning to the page must not replay its completion.
func completionFlash(state func() string) s.Attr {
	amount := ui.NewAnimated(0, ui.Animation{Duration: progressDuration, Ease: ui.EaseOut})
	ui.Watch(state, func(now, was string) {
		if was == "running" && now == "succeeded" {
			amount.Play([]ui.Keyframe{
				{Value: 0},
				{At: hoverDuration, Value: 1, Ease: ui.EaseOut},
				{At: 2 * progressDuration, Value: 0, Ease: ui.EaseOut},
			})
		}
	})
	c := ui.Current()
	return s.Background(func() s.Color {
		t := c.Theme()
		return t.Surface.Mix(t.Resolve(accentSoft).Over(t.Surface), amount.Get())
	})
}

func listIcon(icon *ui.SVG) {
	ui.Box().Style(listIconStyle).Children(func() { ui.Icon(icon).Style(square(iconSmall)) })
}

func disclosureIcon(expanded *ui.Signal[bool]) {
	ui.Icon(iconChevronRight).Style(square(iconSmall), mutedStyle, s.When(expanded, s.Rotate(90)), hoverMotion)
}
