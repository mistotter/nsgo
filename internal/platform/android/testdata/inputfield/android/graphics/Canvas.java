package android.graphics;

public class Canvas {
    public int lastColor;
    public Object lastDrawable;
    public int drawCount;

    public int save() { return 1; }
    public void restoreToCount(int count) {}
    public boolean clipRect(int left, int top, int right, int bottom) { return true; }
}
