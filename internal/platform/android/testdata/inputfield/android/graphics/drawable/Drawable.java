package android.graphics.drawable;

import android.graphics.Canvas;
import android.graphics.Rect;

public class Drawable {
    public int tint;
    private final Rect bounds = new Rect();

    public int getIntrinsicWidth() { return -1; }
    public int getIntrinsicHeight() { return -1; }
    public boolean getPadding(Rect padding) { padding.set(0, 0, 0, 0); return false; }
    public final Rect getBounds() { return bounds; }
    public void setBounds(Rect r) { setBounds(r.left, r.top, r.right, r.bottom); }
    public void setBounds(int l, int t, int r, int b) {
        bounds.set(l, t, r, b);
        onBoundsChange(bounds);
    }
    protected void onBoundsChange(Rect bounds) {}
    public void draw(Canvas canvas) {
        canvas.lastColor = 0;
        canvas.lastDrawable = this;
        canvas.drawCount++;
    }
    /** Only the theme's drawables, tinted 0, are made again. */
    public class ConstantState {
        public Drawable newDrawable(android.content.res.Resources resources) { return new Drawable(); }
    }

    public ConstantState getConstantState() { return new ConstantState(); }
    public Drawable mutate() { return this; }
    public void setTint(int tint) { this.tint = tint; }
}
