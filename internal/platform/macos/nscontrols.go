//go:build darwin && !ios

package macos

import (
	"math"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/platform/apple"
)

// nsControl is a component whose view is one of AppKit's own controls:
// assistive technology reads that view under the element's label and test ID.
type nsControl interface{ control() objc.ID }

// invalidControl is an nsControl whose AppKit subclass exposes AXInvalid.
type invalidControl interface {
	nsControl
	setInvalid(bool)
}

// propsApplier is a component that applies a commit's props together once SetProp has delivered each.
type propsApplier interface{ applyProps() }

// AppKit enum values used by macOS system controls.
const (
	nsControlSizeRegular uint = 0
	nsControlSizeSmall   uint = 1
	nsControlSizeLarge   uint = 3

	nsBezelStylePush  uint = 1
	nsBezelStyleGlass uint = 16 // macOS 26+

	nsTintProminenceNone    int = 1 // macOS 26+
	nsTintProminencePrimary int = 2 // macOS 26+

	nsButtonNoImage      uint = 0
	nsButtonImageOnly    uint = 1
	nsButtonImageLeading uint = 7

	nsAlignNatural = 4

	nsLineBreakTruncatingTail uint = 4

	nsSegmentStyleAutomatic    int  = 0
	nsSegmentTrackingSelectOne uint = 0
	nsSegmentDistributionFill  int  = 1

	nsProgressStyleBar      uint = 0
	nsProgressStyleSpinning uint = 1

	nsImageScaleProportionallyDown uint = 0
)

// Button icon point sizes by NSControlSize.
const (
	nsButtonIconSmall   = 14
	nsButtonIconRegular = 16
	nsButtonIconLarge   = 18
)

var (
	nsButtons         = map[objc.ID]*nsButton{}
	nsSegments        = map[objc.ID]*nsSegmented{}
	classSystemButton objc.Class
	classPopUpButton  objc.Class
	controlTarget     objc.ID
	coreImageOnce     sync.Once
)

func loadCoreImage() {
	coreImageOnce.Do(func() {
		_, _ = purego.Dlopen("/System/Library/Frameworks/CoreImage.framework/CoreImage", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	})
}

func hasGlassBezel() bool { return apple.Class("NSGlassEffectView") != 0 }

func controlsTarget() objc.ID {
	if controlTarget == 0 {
		class := register("NsgoControlTarget", apple.Class("NSObject"), nil, []objc.MethodDef{
			{Cmd: sel("pressed:"), Fn: func(_ objc.ID, _ objc.SEL, sender objc.ID) {
				b := nsButtons[sender]
				if b == nil || b.busy {
					return
				}
				if len(b.entries) > 0 {
					b.openMenu()
					return
				}
				b.cx.Emit("press", nil)
			}},
			{Cmd: sel("segmentChanged:"), Fn: func(_ objc.ID, _ objc.SEL, sender objc.ID) {
				if c := nsSegments[sender]; c != nil {
					c.cx.Emit("change", objc.Send[int](sender, sel("selectedSegment")))
				}
			}},
		})
		controlTarget = objc.ID(class).Send(selNew)
	}
	return controlTarget
}

func buttonAccessMethods() []objc.MethodDef {
	return []objc.MethodDef{
		{Cmd: sel("accessibilityAttributeNames"), Fn: func(self objc.ID, cmd objc.SEL) objc.ID {
			return accessOnMainID(func() objc.ID {
				names := apple.SendSuper[objc.ID](self, cmd)
				if nsButtons[self] == nil || names == 0 {
					return names
				}
				return axAddAttr(names, axAttrInvalid)
			})
		}},
		{Cmd: sel("accessibilityAttributeValue:"), Fn: func(self objc.ID, cmd objc.SEL, name objc.ID) objc.ID {
			return accessOnMainID(func() objc.ID {
				if b := nsButtons[self]; b != nil && apple.GoString(name) == axAttrInvalid {
					return axInvalidValue(b.invalid)
				}
				return apple.SendSuper[objc.ID](self, cmd, name)
			})
		}},
		{Cmd: sel("accessibilityIsAttributeSettable:"), Fn: func(self objc.ID, cmd objc.SEL, name objc.ID) bool {
			return accessOnMain(func() bool {
				if nsButtons[self] != nil && apple.GoString(name) == axAttrInvalid {
					return false
				}
				return apple.SendSuper[bool](self, cmd, name)
			})
		}},
		{Cmd: sel("layout"), Fn: func(self objc.ID, cmd objc.SEL) {
			apple.Super(self, cmd)
			if b := nsButtons[self]; b != nil && b.spinner != 0 {
				b.layoutSpinner()
			}
		}},
	}
}

func ensureButtonClasses() {
	if classSystemButton == 0 {
		classSystemButton = register("NsgoSystemButton", apple.Class("NSButton"), nil, buttonAccessMethods())
	}
	if classPopUpButton == 0 {
		methods := append(buttonAccessMethods(),
			objc.MethodDef{Cmd: sel("mouseDown:"), Fn: func(self objc.ID, cmd objc.SEL, event objc.ID) {
				b := nsButtons[self]
				if b == nil {
					apple.Super(self, cmd, event)
					return
				}
				if !objc.Send[bool](self, sel("isEnabled")) || b.busy {
					return
				}
				if len(b.entries) > 0 {
					b.openMenu()
				}
			}},
			objc.MethodDef{Cmd: sel("performClick:"), Fn: func(self objc.ID, cmd objc.SEL, sender objc.ID) {
				b := nsButtons[self]
				if b == nil {
					apple.Super(self, cmd, sender)
					return
				}
				if !objc.Send[bool](self, sel("isEnabled")) || b.busy {
					return
				}
				if len(b.entries) > 0 {
					b.openMenu()
				}
			}},
		)
		classPopUpButton = register("NsgoPopUpButton", apple.Class("NSPopUpButton"), nil, methods)
	}
}

func nsColorOrNil(c driver.Color) objc.ID {
	if c == 0 {
		return 0
	}
	return nsColor(c)
}

// nsControlImage rasterizes icon.SVG into an autoreleased NSImage of points × points,
// keeping template behavior unless colored with tint on a bordered control.
func nsControlImage(icon driver.MenuIcon, points float64, tint driver.Color, colored bool) objc.ID {
	if icon.SVG == nil || points <= 0 {
		return 0
	}
	drawColor := driver.RGB(0x000000)
	template := icon.IsTemplate()
	if colored && template && tint != 0 {
		drawColor = tint
		template = false
	}
	d := &driver.Drawing{}
	icon.SVG.Draw(d, driver.Size{Width: driver.Points(points), Height: driver.Points(points)}, drawColor)
	nsSize := apple.CGSize{Width: points, Height: points}
	img := objc.ID(apple.Class("NSImage")).Send(selAlloc).Send(sel("initWithSize:"), nsSize)
	if img == 0 {
		return 0
	}
	added := false
	for _, scale := range [2]float64{1, 2} {
		cg := apple.RasterizeDrawing(d, points, points, scale)
		if cg == 0 {
			continue
		}
		rep := objc.ID(apple.Class("NSBitmapImageRep")).Send(selAlloc).Send(sel("initWithCGImage:"), objc.ID(cg))
		apple.Release(cg)
		if rep == 0 {
			continue
		}
		rep.Send(sel("setSize:"), nsSize)
		img.Send(sel("addRepresentation:"), rep)
		rep.Send(selRelease)
		added = true
	}
	if !added {
		img.Send(selRelease)
		return 0
	}
	img.Send(sel("setTemplate:"), template)
	return img.Send(sel("autorelease"))
}

// nsSymbolImage returns an SF Symbol configured for size, weight and optional tint color, or 0 if unknown.
func nsSymbolImage(name string, pointSize, weight float64, tint driver.Color, colored bool) objc.ID {
	if name == "" {
		return 0
	}
	img := objc.ID(apple.Class("NSImage")).Send(sel("imageWithSystemSymbolName:accessibilityDescription:"),
		apple.NSString(name), objc.ID(0))
	if img == 0 {
		return 0
	}
	cfgClass := objc.ID(apple.Class("NSImageSymbolConfiguration"))
	cfg := cfgClass.Send(sel("configurationWithPointSize:weight:"), pointSize, weight)
	if colored && tint != 0 && objc.Send[bool](cfgClass, sel("respondsToSelector:"), sel("configurationWithHierarchicalColor:")) {
		colorCfg := cfgClass.Send(sel("configurationWithHierarchicalColor:"), nsColor(tint))
		if cfg != 0 && colorCfg != 0 {
			cfg = cfg.Send(sel("configurationByApplyingConfiguration:"), colorCfg)
		} else if colorCfg != 0 {
			cfg = colorCfg
		}
	}
	if cfg != 0 {
		if sized := img.Send(sel("imageWithSymbolConfiguration:"), cfg); sized != 0 {
			img = sized
		}
	}
	return img
}

// nsAttributedTitle builds an autoreleased NSAttributedString with font, color and alignment.
func nsAttributedTitle(title string, font objc.ID, color driver.Color, align int) objc.ID {
	attrs := objc.ID(apple.Class("NSMutableDictionary")).Send(sel("dictionary"))
	k := textAttrs()
	if font != 0 {
		attrs.Send(sel("setObject:forKey:"), font, k.font)
	}
	if color != 0 {
		attrs.Send(sel("setObject:forKey:"), nsColor(color), k.color)
	}
	para := objc.ID(apple.Class("NSMutableParagraphStyle")).Send(selAlloc).Send(sel("init"))
	para.Send(selSetAlignment, align)
	para.Send(sel("setLineBreakMode:"), nsLineBreakTruncatingTail)
	attrs.Send(sel("setObject:forKey:"), para, k.paragraph)
	para.Send(selRelease)
	return objc.ID(apple.Class("NSAttributedString")).Send(selAlloc).
		Send(sel("initWithString:attributes:"), apple.NSString(title), attrs).Send(sel("autorelease"))
}

// measureControl reports the control's intrinsic/fitting size to core when it changes.
func measureControl(cx *driver.NativeContext, view objc.ID, asked *driver.Size) {
	fit := objc.Send[apple.CGSize](view, sel("intrinsicContentSize"))
	if fit.Width <= 0 || fit.Height <= 0 {
		fb := objc.Send[apple.CGSize](view, sel("fittingSize"))
		if fit.Width <= 0 {
			fit.Width = fb.Width
		}
		if fit.Height <= 0 {
			fit.Height = fb.Height
		}
	}
	size := driver.Size{Width: driver.Points(math.Ceil(max(fit.Width, 0))), Height: driver.Points(math.Ceil(max(fit.Height, 0)))}
	if size != *asked {
		*asked = size
		cx.SetSize(size)
	}
}

// nsButton is core.SystemButton's macOS component: an NSButton (glass bezel on macOS 26+)
// or an NSPopUpButton when PopUp is set.
type nsButton struct {
	s            *surface
	v            *view
	cx           *driver.NativeContext
	view         objc.ID
	spinner      objc.ID // busy NSProgressIndicator subview
	menu         objc.ID // retained NSMenu for NSPopUpButton
	title        string
	icon         driver.MenuIcon
	symbol       string
	variant      string
	size         string
	tint, onTint driver.Color
	fontScale    float64
	busy         bool
	popUp        bool
	isPopUp      bool
	alignStart   bool
	flushEnd     bool
	semibold     bool
	disabled     bool
	invalid      bool
	asked        driver.Size
	entries      []driver.MenuEntry
}

func newNSButton(s *surface, v *view, cx *driver.NativeContext, popUp bool) driver.NativeComponent {
	ensureButtonClasses()
	b := &nsButton{s: s, v: v, cx: cx, popUp: popUp}
	b.createView(popUp)
	if len(v.menuEntries) > 0 {
		b.setMenu(v.menuEntries)
	}
	return b
}

func (b *nsButton) createView(popUp bool) {
	b.isPopUp = popUp
	if popUp {
		b.view = objc.ID(classPopUpButton).Send(selAlloc).Send(sel("initWithFrame:pullsDown:"), apple.CGRect{}, false)
		b.view.Send(sel("setAutoenablesItems:"), false)
		cell := b.view.Send(sel("cell"))
		cell.Send(sel("setUsesItemFromMenu:"), false)
		cell.Send(sel("setAltersStateOfSelectedItem:"), false)
	} else {
		b.view = objc.ID(classSystemButton).Send(selNew)
		b.view.Send(sel("setButtonType:"), uint(0)) // NSButtonTypeMomentaryLight
	}
	b.view.Send(sel("setTarget:"), controlsTarget())
	b.view.Send(sel("setAction:"), sel("pressed:"))
	nsButtons[b.view] = b
}

func (b *nsButton) swapView(popUp bool) {
	old := b.view
	if b.spinner != 0 {
		b.spinner.Send(sel("removeFromSuperview"))
	}
	if old != 0 {
		delete(nsButtons, old)
		if b.isPopUp {
			old.Send(sel("setMenu:"), objc.ID(0))
		}
		old.Send(sel("setTarget:"), objc.ID(0))
		old.Send(sel("removeFromSuperview"))
		old.Send(selRelease)
	}
	b.createView(popUp)
	b.view.Send(selSetAutoresizingMask, uint(widthHeightSizable))
	b.view.Send(selSetFrame, objc.Send[apple.CGRect](b.v.native, selBounds))
	b.v.children().Send(selAddSubview, b.view)
	b.v.componentView = b.view
	b.v.surface.directTree(b.view)
	if b.isPopUp && b.menu != 0 {
		b.view.Send(sel("setMenu:"), b.menu)
	}
	if b.spinner != 0 {
		b.view.Send(selAddSubview, b.spinner)
	}
}

func (b *nsButton) View() any { return b.view }

func (b *nsButton) control() objc.ID { return b.view }

func (b *nsButton) setInvalid(invalid bool) { b.invalid = invalid }

func (b *nsButton) SetProp(name string, value any) {
	switch name {
	case "title":
		b.title, _ = value.(string)
	case "icon":
		b.icon, _ = value.(driver.MenuIcon)
	case "symbol":
		b.symbol, _ = value.(string)
	case "variant":
		b.variant, _ = value.(string)
	case "size":
		b.size, _ = value.(string)
	case "tint":
		b.tint, _ = value.(driver.Color)
	case "onTint":
		b.onTint, _ = value.(driver.Color)
	case "fontScale":
		b.fontScale, _ = value.(float64)
	case "busy":
		b.busy, _ = value.(bool)
	case "popUp":
		b.popUp, _ = value.(bool)
	case "alignStart":
		b.alignStart, _ = value.(bool)
	case "flushEnd":
		b.flushEnd, _ = value.(bool)
	case "semibold":
		b.semibold, _ = value.(bool)
	case "disabled":
		b.disabled, _ = value.(bool)
	}
}

func (b *nsButton) applyProps() {
	if b.popUp != b.isPopUp {
		b.swapView(b.popUp)
	}
	controlSize, iconPoints := nsControlSizeRegular, float64(nsButtonIconRegular)
	switch b.size {
	case "small":
		controlSize, iconPoints = nsControlSizeSmall, nsButtonIconSmall
	case "large":
		controlSize, iconPoints = nsControlSizeLarge, nsButtonIconLarge
	}
	b.view.Send(sel("setControlSize:"), controlSize)

	fontClass := objc.ID(apple.Class("NSFont"))
	fontSize := objc.Send[float64](fontClass, sel("systemFontSizeForControlSize:"), controlSize)
	if b.fontScale > 0 {
		fontSize *= b.fontScale
	}
	weight := 0.0
	if b.semibold {
		weight = 0.3 // NSFontWeightSemibold
	}
	font := fontClass.Send(sel("systemFontOfSize:weight:"), fontSize, weight)
	b.view.Send(sel("setFont:"), font)

	bordered := b.variant != "plain"
	fgColor := b.tint
	hasProminence := objc.Send[bool](b.view, sel("respondsToSelector:"), sel("setTintProminence:"))
	switch b.variant {
	case "plain":
		b.view.Send(sel("setBordered:"), false)
		b.view.Send(sel("setBezelColor:"), objc.ID(0))
		if hasProminence {
			b.view.Send(sel("setTintProminence:"), nsTintProminenceNone)
		}
		b.view.Send(sel("setContentTintColor:"), nsColorOrNil(b.tint))
	case "prominent":
		b.view.Send(sel("setBordered:"), true)
		bezel := nsBezelStylePush
		if hasGlassBezel() {
			bezel = nsBezelStyleGlass
		}
		b.view.Send(sel("setBezelStyle:"), bezel)
		b.view.Send(sel("setBezelColor:"), nsColorOrNil(b.tint))
		if hasProminence {
			b.view.Send(sel("setTintProminence:"), nsTintProminencePrimary)
		}
		b.view.Send(sel("setContentTintColor:"), nsColorOrNil(b.onTint))
		fgColor = b.onTint
	default:
		b.view.Send(sel("setBordered:"), true)
		bezel := nsBezelStylePush
		if hasGlassBezel() {
			bezel = nsBezelStyleGlass
		}
		b.view.Send(sel("setBezelStyle:"), bezel)
		b.view.Send(sel("setBezelColor:"), objc.ID(0))
		if hasProminence {
			b.view.Send(sel("setTintProminence:"), nsTintProminenceNone)
		}
		b.view.Send(sel("setContentTintColor:"), nsColorOrNil(b.tint))
	}

	align := nsAlignCenter
	if b.alignStart {
		align = nsAlignNatural
	}
	b.view.Send(selSetAlignment, align)

	var img objc.ID
	if !b.busy {
		colored := bordered || b.isPopUp
		img = nsSymbolImage(b.symbol, fontSize, weight, fgColor, colored)
		if img == 0 {
			img = nsControlImage(b.icon, iconPoints, fgColor, colored)
		}
	}

	if b.isPopUp {
		cell := b.view.Send(sel("cell"))
		face := objc.ID(apple.Class("NSMenuItem")).Send(selAlloc).Send(sel("initWithTitle:action:keyEquivalent:"),
			apple.NSString(b.title), objc.SEL(0), apple.NSString(""))
		if b.title != "" && fgColor != 0 {
			face.Send(sel("setAttributedTitle:"), nsAttributedTitle(b.title, font, fgColor, align))
		}
		if img != 0 {
			face.Send(sel("setImage:"), img)
		}
		cell.Send(sel("setMenuItem:"), face)
		face.Send(selRelease)
	} else {
		b.view.Send(sel("setTitle:"), apple.NSString(b.title))
		if b.title != "" && fgColor != 0 {
			b.view.Send(sel("setAttributedTitle:"), nsAttributedTitle(b.title, font, fgColor, align))
		}
		b.view.Send(sel("setImage:"), img)
		switch {
		case img == 0:
			b.view.Send(sel("setImagePosition:"), nsButtonNoImage)
		case b.title == "":
			b.view.Send(sel("setImagePosition:"), nsButtonImageOnly)
		default:
			b.view.Send(sel("setImagePosition:"), nsButtonImageLeading)
			b.view.Send(sel("setImageHugsTitle:"), true)
		}
	}

	b.syncSpinner()
	b.view.Send(sel("setEnabled:"), !b.disabled)
	measureControl(b.cx, b.view, &b.asked)
}

func (b *nsButton) syncSpinner() {
	if b.busy {
		if b.spinner == 0 {
			sp := objc.ID(apple.Class("NSProgressIndicator")).Send(selNew)
			sp.Send(sel("setStyle:"), nsProgressStyleSpinning)
			sp.Send(sel("setIndeterminate:"), true)
			sp.Send(sel("setControlSize:"), nsControlSizeSmall)
			sp.Send(sel("setDisplayedWhenStopped:"), false)
			sp.Send(selSetAccessibilityElement, false)
			b.view.Send(selAddSubview, sp)
			b.spinner = sp
		}
		b.spinner.Send(sel("setHidden:"), false)
		b.spinner.Send(sel("startAnimation:"), objc.ID(0))
		b.layoutSpinner()
		return
	}
	if b.spinner != 0 {
		b.spinner.Send(sel("stopAnimation:"), objc.ID(0))
		b.spinner.Send(sel("setHidden:"), true)
	}
}

func (b *nsButton) layoutSpinner() {
	if b.spinner == 0 {
		return
	}
	bounds := objc.Send[apple.CGRect](b.view, selBounds)
	fit := objc.Send[apple.CGSize](b.spinner, sel("fittingSize"))
	side := fit.Height
	if side <= 0 {
		side = 16
	}
	x := (bounds.Size.Width - side) / 2
	if b.title != "" {
		x = 8
	}
	y := (bounds.Size.Height - side) / 2
	b.spinner.Send(selSetFrame, apple.Rect(max(x, 0), max(y, 0), side, side))
}

func (b *nsButton) setMenu(entries []driver.MenuEntry) {
	b.entries = entries
	if b.menu != 0 {
		if b.isPopUp {
			b.view.Send(sel("setMenu:"), objc.ID(0))
		}
		b.menu.Send(selRelease)
		b.menu = 0
	}
	if len(entries) > 0 && b.s != nil {
		b.s.ensureMenuTarget()
		b.menu = b.s.submenu("", entries)
		b.s.directMenu(b.menu)
		if b.isPopUp {
			b.view.Send(sel("setMenu:"), b.menu)
		}
	}
}

func (b *nsButton) openMenu() {
	if b.busy || len(b.entries) == 0 || b.s == nil || b.s.closed {
		return
	}
	b.s.ensureMenuTarget()
	menu := b.s.submenu("", b.entries)
	b.s.directMenu(menu)
	var posItem objc.ID
	if b.isPopUp {
		n := objc.Send[int](menu, sel("numberOfItems"))
		for i := range n {
			if it := menu.Send(selItemAtIndex, i); objc.Send[int](it, sel("state")) == 1 {
				posItem = it
				break
			}
		}
	}
	bounds := objc.Send[apple.CGRect](b.v.native, selBounds)
	inRoot := objc.Send[apple.CGRect](b.v.native, sel("convertRect:toView:"), bounds, b.s.native)
	from := driver.Bounds{
		Origin: driver.Point{X: driver.Points(inRoot.Origin.X), Y: driver.Points(inRoot.Origin.Y)},
		Size:   driver.Size{Width: driver.Points(inRoot.Size.Width), Height: driver.Points(inRoot.Size.Height)},
	}
	p := driver.Point{X: from.Origin.X, Y: from.Origin.Y + from.Size.Height}
	if b.isPopUp {
		p = from.Origin
	}
	b.s.closePopup()
	b.s.popup = menu
	id := b.v.id
	isPopUp := b.isPopUp
	schedulePopup(func() { b.s.showButtonMenu(menu, posItem, p, from, id, isPopUp) })
}

func (b *nsButton) Command(name string, _ any) {
	if name == "activate" && objc.Send[bool](b.view, sel("isEnabled")) && !b.busy {
		b.view.Send(sel("window")).Send(sel("makeFirstResponder:"), b.view)
		b.view.Send(sel("performClick:"), objc.ID(0))
	}
}

func (b *nsButton) Close() {
	delete(nsButtons, b.view)
	if b.spinner != 0 {
		b.spinner.Send(sel("stopAnimation:"), objc.ID(0))
		b.spinner.Send(sel("removeFromSuperview"))
		b.spinner.Send(selRelease)
		b.spinner = 0
	}
	if b.menu != 0 {
		if b.isPopUp {
			b.view.Send(sel("setMenu:"), objc.ID(0))
		}
		b.menu.Send(selRelease)
		b.menu = 0
	}
	b.view.Send(sel("setTarget:"), objc.ID(0))
	b.view.Send(selRelease)
}

// nsSegmented is core.SystemSegmented's macOS component: an NSSegmentedControl.
type nsSegmented struct {
	cx         *driver.NativeContext
	view       objc.ID
	items      []driver.SegmentItem
	selected   int
	disabled   bool
	fontScale  float64
	scaledFont bool // the view has a font of a scale other than 1
	fresh      bool
	asked      driver.Size
}

func newNSSegmented(cx *driver.NativeContext) driver.NativeComponent {
	c := &nsSegmented{cx: cx, selected: -1, view: objc.ID(apple.Class("NSSegmentedControl")).Send(selNew)}
	c.view.Send(sel("setSegmentStyle:"), nsSegmentStyleAutomatic)
	c.view.Send(sel("setTrackingMode:"), nsSegmentTrackingSelectOne)
	c.view.Send(sel("setSegmentDistribution:"), nsSegmentDistributionFill)
	c.view.Send(sel("setTarget:"), controlsTarget())
	c.view.Send(sel("setAction:"), sel("segmentChanged:"))
	nsSegments[c.view] = c
	return c
}

func (c *nsSegmented) View() any { return c.view }

func (c *nsSegmented) control() objc.ID { return c.view }

func (c *nsSegmented) SetProp(name string, value any) {
	switch name {
	case "items":
		c.items, _ = value.([]driver.SegmentItem)
		c.fresh = true
	case "selectedIndex":
		c.selected = -1
		if i, ok := value.(int); ok {
			c.selected = i
		}
	case "disabled":
		c.disabled, _ = value.(bool)
	case "fontScale":
		c.fontScale, _ = value.(float64)
	}
}

func (c *nsSegmented) applyProps() {
	// A scale that returns to 1 has to replace the scaled font.
	if c.fontScale > 0 && (c.fontScale != 1 || c.scaledFont) {
		c.scaledFont = c.fontScale != 1
		fontClass := objc.ID(apple.Class("NSFont"))
		size := objc.Send[float64](fontClass, sel("systemFontSizeForControlSize:"), nsControlSizeRegular) * c.fontScale
		c.view.Send(sel("setFont:"), fontClass.Send(sel("systemFontOfSize:weight:"), size, 0.0))
	}
	if c.fresh {
		c.fresh = false
		c.view.Send(sel("setSegmentCount:"), len(c.items))
		for i, it := range c.items {
			if img := nsControlImage(it.Icon, nsButtonIconRegular, 0, false); it.Title == "" && img != 0 {
				c.view.Send(sel("setLabel:forSegment:"), apple.NSString(""), i)
				c.view.Send(sel("setImage:forSegment:"), img, i)
				c.view.Send(sel("setImageScaling:forSegment:"), nsImageScaleProportionallyDown, i)
			} else {
				c.view.Send(sel("setImage:forSegment:"), objc.ID(0), i)
				c.view.Send(sel("setLabel:forSegment:"), apple.NSString(it.Title), i)
			}
			c.view.Send(sel("setEnabled:forSegment:"), !it.Disabled, i)
		}
	}
	selected := -1
	if c.selected >= 0 && c.selected < len(c.items) {
		selected = c.selected
	}
	if objc.Send[int](c.view, sel("selectedSegment")) != selected {
		c.view.Send(sel("setSelectedSegment:"), selected)
	}
	c.view.Send(sel("setEnabled:"), !c.disabled)
	measureControl(c.cx, c.view, &c.asked)
}

func (c *nsSegmented) selectIndex(index int) bool {
	if index < 0 || index >= len(c.items) {
		return false
	}
	if !objc.Send[bool](c.view, sel("isEnabled")) || !objc.Send[bool](c.view, sel("isEnabledForSegment:"), index) {
		return false
	}
	if objc.Send[int](c.view, sel("selectedSegment")) != index {
		c.view.Send(sel("setSelectedSegment:"), index)
		c.view.Send(sel("sendAction:to:"), sel("segmentChanged:"), controlsTarget())
	}
	return true
}

func (c *nsSegmented) Command(string, any) {}

func (c *nsSegmented) Close() {
	delete(nsSegments, c.view)
	c.view.Send(sel("setTarget:"), objc.ID(0))
	c.view.Send(selRelease)
}

// nsProgress is core.SystemProgress's macOS component: an NSProgressIndicator bar.
type nsProgress struct {
	cx    *driver.NativeContext
	view  objc.ID
	value float64
	tint  driver.Color
	asked driver.Size
}

func newNSProgress(cx *driver.NativeContext) driver.NativeComponent {
	v := objc.ID(apple.Class("NSProgressIndicator")).Send(selNew)
	v.Send(sel("setStyle:"), nsProgressStyleBar)
	v.Send(sel("setIndeterminate:"), false)
	v.Send(sel("setMinValue:"), 0.0)
	v.Send(sel("setMaxValue:"), 1.0)
	v.Send(sel("setControlSize:"), nsControlSizeRegular)
	return &nsProgress{cx: cx, view: v}
}

func (p *nsProgress) View() any { return p.view }

func (p *nsProgress) control() objc.ID { return p.view }

func (p *nsProgress) SetProp(name string, value any) {
	switch name {
	case "value":
		p.value, _ = value.(float64)
	case "tint":
		p.tint, _ = value.(driver.Color)
	}
}

func (p *nsProgress) applyProps() {
	p.view.Send(sel("setDoubleValue:"), p.value)
	p.applyTint()
	fit := objc.Send[apple.CGSize](p.view, sel("intrinsicContentSize"))
	if fit.Height <= 0 {
		fit = objc.Send[apple.CGSize](p.view, sel("fittingSize"))
	}
	if size := (driver.Size{Height: driver.Points(math.Ceil(max(fit.Height, 0)))}); size != p.asked {
		p.asked = size
		p.cx.SetSize(size)
	}
}

// applyTint shifts the indicator's filled bar to p.tint via Core Image filters when p.tint
// differs from the system accent color, keeping the neutral gray track unchanged.
func (p *nsProgress) applyTint() {
	if p.tint == 0 {
		p.view.Send(sel("setContentFilters:"), nsArray(nil))
		return
	}
	accent := systemAccentColor(p.view.Send(sel("effectiveAppearance")))
	if colorsClose(p.tint, accent) {
		p.view.Send(sel("setContentFilters:"), nsArray(nil))
		return
	}
	loadCoreImage()
	ciClass := objc.ID(apple.Class("CIFilter"))
	if ciClass == 0 {
		return
	}
	ah, as, _ := colorHSB(accent)
	th, ts, _ := colorHSB(p.tint)
	var filters []objc.ID
	if as > 0.05 {
		if delta := wrapRadians((th - ah) * 2 * math.Pi); math.Abs(delta) > 0.01 {
			if f := ciClass.Send(sel("filterWithName:"), apple.NSString("CIHueAdjust")); f != 0 {
				f.Send(sel("setValue:forKey:"), objc.ID(apple.Class("NSNumber")).Send(sel("numberWithDouble:"), delta), apple.NSString("inputAngle"))
				filters = append(filters, f)
			}
		}
		if satScale := min(max(ts/as, 0), 2); math.Abs(satScale-1) > 0.02 {
			if f := ciClass.Send(sel("filterWithName:"), apple.NSString("CIColorControls")); f != 0 {
				f.Send(sel("setValue:forKey:"), objc.ID(apple.Class("NSNumber")).Send(sel("numberWithDouble:"), satScale), apple.NSString("inputSaturation"))
				filters = append(filters, f)
			}
		}
	}
	p.view.Send(sel("setLayerUsesCoreImageFilters:"), len(filters) > 0)
	p.view.Send(sel("setContentFilters:"), nsArray(filters))
}

func colorsClose(a, b driver.Color) bool {
	if b == 0 {
		return false
	}
	ar, ag, ab, _ := a.Components()
	br, bg, bb, _ := b.Components()
	return math.Abs(ar-br) < 0.02 && math.Abs(ag-bg) < 0.02 && math.Abs(ab-bb) < 0.02
}

func colorHSB(c driver.Color) (h, s, b float64) {
	r, g, bl, _ := c.Components()
	hi := max(r, max(g, bl))
	lo := min(r, min(g, bl))
	d := hi - lo
	b = hi
	if hi > 0 {
		s = d / hi
	}
	if d > 0 {
		switch hi {
		case r:
			h = math.Mod((g-bl)/d, 6) / 6
		case g:
			h = ((bl-r)/d + 2) / 6
		default:
			h = ((r-g)/d + 4) / 6
		}
		if h < 0 {
			h++
		}
	}
	return h, s, b
}

func wrapRadians(rad float64) float64 {
	for rad > math.Pi {
		rad -= 2 * math.Pi
	}
	for rad < -math.Pi {
		rad += 2 * math.Pi
	}
	return rad
}

func (p *nsProgress) Command(string, any) {}

func (p *nsProgress) Close() { p.view.Send(selRelease) }
