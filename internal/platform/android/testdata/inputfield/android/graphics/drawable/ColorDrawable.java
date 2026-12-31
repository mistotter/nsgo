package android.graphics.drawable;

import android.graphics.Canvas;

public class ColorDrawable extends Drawable {
    private int color;

    public ColorDrawable(int color) { this.color = color; }
    public int getColor() { return color; }
    public void setColor(int color) { this.color = color; }

    @Override
    public void draw(Canvas canvas) {
        canvas.lastColor = color;
        canvas.lastDrawable = this;
        canvas.drawCount++;
    }
}
