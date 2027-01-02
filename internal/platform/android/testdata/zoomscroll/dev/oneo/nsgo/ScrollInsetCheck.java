package dev.oneo.nsgo;

import android.content.Context;
import android.view.View;
import android.widget.FrameLayout;

import java.util.ArrayList;
import java.util.List;

/**
 * Checks that Scroller.configure reports the updated logical offset whenever a
 * content inset change moves offsetX()/offsetY() without changing getScrollX()/
 * getScrollY(), while avoiding duplicate reports when insets stay unchanged or
 * a synchronous scroll already notified the host.
 */
public final class ScrollInsetCheck {
    private static final class Report {
        final float x, y, zoom;

        Report(float x, float y, float zoom) {
            this.x = x;
            this.y = y;
            this.zoom = zoom;
        }

        @Override
        public String toString() {
            return "(" + x + ", " + y + ", zoom=" + zoom + ")";
        }
    }

    private static final class Host implements Scrolling.Host {
        final List<Report> reports = new ArrayList<>();

        @Override public void scrollEvent(int kind, float x, float y, float zoom) {}
        @Override public void scrolled(float x, float y, float zoom) { reports.add(new Report(x, y, zoom)); }
        @Override public boolean dismissKeyboard() { return false; }
        @Override public boolean onInput(float rawX, float rawY) { return false; }
        @Override public boolean handlesTap(float rawX, float rawY) { return false; }

        void expectNone(String label) {
            if (!reports.isEmpty()) {
                throw new AssertionError(label + ": expected no scroll reports, got " + reports);
            }
        }

        void expectOne(String label, float x, float y, float zoom) {
            if (reports.size() != 1) {
                throw new AssertionError(label + ": expected 1 scroll report (" + x + ", " + y + ", zoom=" + zoom
                        + "), got " + reports);
            }
            Report r = reports.remove(0);
            if (Math.abs(r.x - x) > 1e-4f || Math.abs(r.y - y) > 1e-4f || Math.abs(r.zoom - zoom) > 1e-4f) {
                throw new AssertionError(label + ": expected (" + x + ", " + y + ", zoom=" + zoom + "), got " + r);
            }
        }
    }

    public static void main(String[] args) {
        checkVScroll();
        checkVScrollRefreshing();
        checkHScroll();
        checkZoomScroll();
    }

    private static void checkVScroll() {
        Context ctx = new Context();
        FrameLayout frame = new FrameLayout(ctx);
        View content = new View(ctx);
        content.setSize(400, 2000);
        Host host = new Host();
        Scrolling.VScroll scroll = new Scrolling.VScroll(ctx, host, 2f, content, frame);
        scroll.setOnScrollChangeListener((v, x, y, oldX, oldY) -> host.scrolled(scroll.offsetX(), scroll.offsetY(), 1));
        scroll.setSize(400, 800);
        scroll.addView(content);
        frame.addView(scroll);

        // Zero insets on initial configure do not move the offset from (0, 0).
        Scrolling.Config zero = new Scrolling.Config();
        scroll.configure(zero);
        host.expectNone("initial zero inset");

        // Initial non-zero top inset (e.g. below a large title header) reports -insetTop.
        Scrolling.Config header = new Scrolling.Config();
        header.insetTop = 88f;
        header.headerInset = 88f;
        scroll.configure(header);
        host.expectOne("initial header inset", 0f, -88f, 1f);

        // Re-configuring with unchanged insets must not emit a duplicate report.
        Scrolling.Config sameInset = new Scrolling.Config();
        sameInset.insetTop = 88f;
        sameInset.headerInset = 88f;
        sameInset.hideIndicator = true;
        scroll.configure(sameInset);
        host.expectNone("unchanged inset reconfigure");

        // Changing inset while resting at the top (e.g. rotation) reports the new resting offset.
        Scrolling.Config rotated = new Scrolling.Config();
        rotated.insetTop = 56f;
        rotated.headerInset = 56f;
        scroll.configure(rotated);
        host.expectOne("inset change at rest", 0f, -56f, 1f);

        // Scroll down to logical offset 144 (scrollY = (144 + 56) * 2 = 400).
        scroll.scrollToPoints(0f, 144f, false);
        host.expectOne("scrollTo while inset", 0f, 144f, 1f);

        // Changing inset while scrolled shifts offsetY by the inset delta (200 - 88 = 112).
        scroll.configure(header);
        host.expectOne("inset change while scrolled", 0f, 112f, 1f);

        // Re-configuring again with the same inset while scrolled does not report again.
        scroll.configure(header);
        host.expectNone("unchanged inset while scrolled");
    }

    private static void checkVScrollRefreshing() {
        // 1. Turning refreshing on at rest while top inset changes reports once.
        Context ctx = new Context();
        FrameLayout frame = new FrameLayout(ctx);
        View content = new View(ctx);
        content.setSize(400, 2000);
        Host host = new Host();
        Scrolling.VScroll atRest = new Scrolling.VScroll(ctx, host, 1f, content, frame);
        atRest.setOnScrollChangeListener((v, x, y, oldX, oldY) -> host.scrolled(atRest.offsetX(), atRest.offsetY(), 1));
        atRest.setSize(400, 800);
        atRest.addView(content);
        frame.addView(atRest);

        Scrolling.Config c = new Scrolling.Config();
        c.insetTop = 88f;
        c.refreshing = true;
        atRest.configure(c);
        host.expectOne("refreshing on with inset at rest", 0f, -88f, 1f);

        // Inset change while already refreshing reports once.
        Scrolling.Config c2 = new Scrolling.Config();
        c2.insetTop = 56f;
        c2.refreshing = true;
        atRest.configure(c2);
        host.expectOne("inset change while already refreshing", 0f, -56f, 1f);

        // 2. Turning refreshing on while scrolled shifts scrollY synchronously via OnScrollChangeListener;
        // configure must not emit a duplicate report.
        FrameLayout frame2 = new FrameLayout(ctx);
        View content2 = new View(ctx);
        content2.setSize(400, 2000);
        Host host2 = new Host();
        Scrolling.VScroll scrolled = new Scrolling.VScroll(ctx, host2, 1f, content2, frame2);
        scrolled.setOnScrollChangeListener((v, x, y, oldX, oldY) -> host2.scrolled(scrolled.offsetX(), scrolled.offsetY(), 1));
        scrolled.setSize(400, 800);
        scrolled.addView(content2);
        frame2.addView(scrolled);
        scrolled.scrollToPoints(0f, 200f, false);
        host2.expectOne("initial scroll before refresh", 0f, 200f, 1f);

        scrolled.configure(c);
        host2.expectOne("refreshing on with inset while scrolled", 0f, 112f, 1f);
    }

    private static void checkHScroll() {
        Context ctx = new Context();
        FrameLayout frame = new FrameLayout(ctx);
        View content = new View(ctx);
        content.setSize(2000, 400);
        Host host = new Host();
        Scrolling.HScroll scroll = new Scrolling.HScroll(ctx, host, 2f, content, frame);
        scroll.setOnScrollChangeListener((v, x, y, oldX, oldY) -> host.scrolled(scroll.offsetX(), scroll.offsetY(), 1));
        scroll.setSize(800, 400);
        scroll.addView(content);
        frame.addView(scroll);

        Scrolling.Config c = new Scrolling.Config();
        c.horizontal = true;
        c.insetLeft = 40f;
        scroll.configure(c);
        host.expectOne("initial horizontal inset", -40f, 0f, 1f);

        scroll.configure(c);
        host.expectNone("unchanged horizontal inset");

        // Scroll to offsetX = 60 (scrollX = (60 + 40) * 2 = 200), then change insetLeft to 20 -> offsetX = 80.
        scroll.scrollToPoints(60f, 0f, false);
        host.expectOne("horizontal scrollTo", 60f, 0f, 1f);

        Scrolling.Config c2 = new Scrolling.Config();
        c2.horizontal = true;
        c2.insetLeft = 20f;
        scroll.configure(c2);
        host.expectOne("horizontal inset change while scrolled", 80f, 0f, 1f);
    }

    private static void checkZoomScroll() {
        Context ctx = new Context();
        View content = new View(ctx);
        content.setSize(1000, 2000);
        Host host = new Host();
        Scrolling.ZoomScroll scroll = new Scrolling.ZoomScroll(ctx, host, 2f, content);
        scroll.setSize(400, 800);
        scroll.addView(content);

        // Zero insets on initial configure emit nothing.
        Scrolling.Config zero = new Scrolling.Config();
        zero.minZoom = 1f;
        zero.maxZoom = 3f;
        zero.zoom = 1f;
        scroll.configure(zero);
        host.expectNone("zoom initial zero inset");

        // Non-zero insets on configure report (-insetLeft, -insetTop).
        Scrolling.Config c = new Scrolling.Config();
        c.minZoom = 1f;
        c.maxZoom = 3f;
        c.zoom = 1f;
        c.insetTop = 88f;
        c.insetLeft = 16f;
        scroll.configure(c);
        host.expectOne("zoom initial inset", -16f, -88f, 1f);

        scroll.configure(c);
        host.expectNone("zoom unchanged inset");

        // Scroll within range (scrollY = (112 + 88) * 2 = 400), then shrink insetTop 88 -> 56 -> offsetY = 144.
        scroll.scrollToPoints(-16f, 112f, false);
        host.expectOne("zoom scrollTo", -16f, 112f, 1f);

        Scrolling.Config c2 = new Scrolling.Config();
        c2.minZoom = 1f;
        c2.maxZoom = 3f;
        c2.zoom = 1f;
        c2.insetTop = 56f;
        c2.insetLeft = 16f;
        scroll.configure(c2);
        host.expectOne("zoom inset change while scrolled", -16f, 144f, 1f);

        // Scroll to the end: maxY = 2000 + 56*2 - 800 = 1312 -> offsetY = 1312/2 - 56 = 600.
        // Shrinking insetTop 56 -> 0 makes maxY = 1200, so moveTo clamps scrollY (1312 -> 1200)
        // and onScrollChanged reports offsetY = 600 once; configure must not report a second time.
        scroll.scrollToPoints(-16f, 600f, false);
        host.expectOne("zoom scrollTo end", -16f, 600f, 1f);

        Scrolling.Config c3 = new Scrolling.Config();
        c3.minZoom = 1f;
        c3.maxZoom = 3f;
        c3.zoom = 1f;
        c3.insetTop = 0f;
        c3.insetLeft = 16f;
        scroll.configure(c3);
        host.expectOne("zoom inset shrink clamped at end", -16f, 600f, 1f);
    }
}
