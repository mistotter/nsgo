package dev.oneo.nsgo;

import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Rect;
import android.graphics.drawable.Drawable;
import android.view.KeyEvent;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputConnection;
import android.view.inputmethod.TextAttribute;
import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.DataInputStream;
import java.io.DataOutputStream;
import java.io.IOException;
import java.util.ArrayList;
import java.util.List;

/** Checks what InputField takes of the user's edits, what it reports of them, and that props the app takes back leave no trace. */
public final class InputEditsCheck {
    /** One field's props, each at its default. */
    private static final class Props {
        boolean multiline, readonly, masked, pasteReport, hideCaret;
        int keyboard, maxLength, placeholder, caret, highlight;
        float density = 1f;
        String autofill = "-";
    }

    private static final class Fixture {
        final List<String> events = new ArrayList<>();
        final InputField field;
        final InputConnection ic;
        boolean pastes = true;

        Fixture() throws IOException {
            this(new Props());
        }

        Fixture(Props props) throws IOException {
            Context context = new Context() {
                @Override public Object getSystemService(String name) {
                    return name.equals(CLIPBOARD_SERVICE) ? new Clipboard() : null;
                }
            };
            field = new InputField(context, new InputField.Listener() {
                @Override public boolean has(int kind) { return kind != Protocol.EVENT_PASTE || pastes; }

                @Override public void send(int kind, long count, int index, String text, boolean finished) {
                    if (kind == Protocol.EVENT_CHANGE_TEXT) events.add("change:" + text);
                    else if (kind == Protocol.EVENT_KEY_PRESS) events.add("key:" + text);
                    else if (kind == Protocol.EVENT_SUBMIT_EDITING) events.add("submit:" + text);
                }

                @Override public void blur() {}
                @Override public boolean keyBinding(KeyEvent event) { return false; }
                @Override public void caret(float x, float y, float w, float h) {}
                @Override public void paste(String text, String data) { events.add("paste:" + text); }
                @Override public void scroll(float x, float y, float maxY) {}
                @Override public void editAction(int action) {}
                @Override public void contextMenu(float x, float y, int edits) {}
            });
            field.requestFocus();
            ic = field.onCreateInputConnection(new EditorInfo());
            // As TextView's own text has its filters.
            configure(props);
            field.getText().setFilters(field.getFilters());
        }

        void configure(Props p) throws IOException {
            ByteArrayOutputStream buf = new ByteArrayOutputStream();
            DataOutputStream out = new DataOutputStream(buf);
            out.writeByte(p.multiline ? 1 : 0);
            out.writeInt(p.maxLength);
            out.writeByte(InputField.BLUR_AND_SUBMIT);
            out.writeByte(0); // returnKey
            out.writeByte(0); // capitalize
            out.writeByte(p.hideCaret ? 2 : 0); // flags
            out.writeInt(p.autofill.length());
            out.writeBytes(p.autofill);
            out.writeInt(p.placeholder);
            out.writeInt(p.caret);
            out.writeByte(p.pasteReport ? 1 : 0);
            for (int i = 0; i < 4; i++) out.writeFloat(0);
            out.writeInt(p.highlight);
            field.configure(new DataInputStream(new ByteArrayInputStream(buf.toByteArray())), p.keyboard, p.masked, p.readonly, false, p.density);
        }

        void expect(String name, String want) {
            String got = String.join(" ", events).replace("\n", "\\n") + "|" + field.getText().toString().replace("\n", "\\n");
            check(name, got, want);
            events.clear();
        }
    }

    private static final class Clipboard extends ClipboardManager {
        @Override public boolean hasPrimaryClip() { return true; }
        @Override public ClipData getPrimaryClip() {
            return new ClipData() {
                @Override public int getItemCount() { return 1; }
                @Override public Item getItemAt(int index) {
                    return new Item() {
                        @Override public CharSequence getText() { return "clip"; }
                    };
                }
            };
        }
    }

    private static KeyEvent key(int c, boolean shift) {
        return new KeyEvent() {
            @Override public int getUnicodeChar() { return c; }
            @Override public boolean isShiftPressed() { return shift; }
        };
    }

    private static void check(String name, Object got, Object want) {
        if (!String.valueOf(got).equals(String.valueOf(want))) throw new AssertionError(name + ": got " + got + ", want " + want);
    }

    public static void main(String[] args) throws Exception {
        lines();
        keys();
        readonly();
        pastes();
        reset();
        focusedCaretColor();
        numberLanguage();
        heldValues();
    }

    /** A value set during a composition shows once it ends with nothing committed or the text the app has heard, unreported; a commit of other text is a newer edit, as field.State has it. */
    private static void heldValues() throws Exception {
        for (String value : new String[] {"X", "", "start"}) {
            Fixture f = composing("the app's", value);
            f.ic.setComposingText("", 1);
            f.ic.finishComposingText();
            f.field.flushPosted();
            f.expect("a cancel over " + value, "key:Backspace|" + value);
            check("the caret's place in " + value, f.field.getSelectionEnd() <= value.length(), true);
            f.ic.commitText("!", 1);
            check("typing after it reports one edit", f.events.size(), 2);
        }
        Fixture f = composing("X");
        f.ic.commitText("\u4f60", 1);
        f.expect("a commit", "key:\u4f60 change:start\u4f60|start\u4f60");
        f = composing("X");
        f.ic.finishComposingText();
        f.field.flushPosted();
        f.expect("a commit as composed", "|X");
        f = composing("X");
        f.field.clearFocus();
        f.field.flushPosted();
        f.expect("the focus lost", "|X");
        f = composing("X");
        f.field.commitComposition();
        f.expect("the app's end", "|X");
        f = composing();
        f.ic.finishComposingText();
        f.expect("a commit with no value", "|startni");
        // A keyboard takes a word back to compose with no edit.
        f = new Fixture();
        f.field.setValue("word", f.field.count);
        f.ic.setComposingRegion(0, 4);
        f.field.setValue("X", f.field.count);
        f.ic.finishComposingText();
        f.expect("a word taken back", "|X");
    }

    private static Fixture composing(String... values) throws IOException {
        Fixture f = new Fixture();
        f.field.setValue("start", f.field.count);
        f.ic.setComposingText("ni", 1);
        f.events.clear();
        for (String v : values) f.field.setValue(v, f.field.count);
        f.expect("held", "|startni");
        return f;
    }

    /** A single line takes no line break, whatever brings it; MaxLength bounds edits, not a value already longer. */
    private static void lines() throws Exception {
        Fixture f = new Fixture();
        f.ic.commitText("a\nb", 1);
        f.expect("lines committed", "key:a\\nb change:a b|a b");
        f.ic.commitText("\n", 1);
        f.expect("a committed line break", "key:Enter submit:a b|a b");
        f.field.onKeyDown(KeyEvent.KEYCODE_ENTER, key(10, true));
        f.expect("Shift+Enter", "key:Enter submit:a b|a b");

        Props p = new Props();
        p.maxLength = 3;
        Fixture limited = new Fixture(p);
        limited.field.setValue("abcdef", limited.field.count);
        limited.expect("a value over MaxLength", "|abcdef");
        limited.ic.commitText("x", 1);
        limited.expect("typing over MaxLength", "key:x|abcdef");
        p.multiline = true;
        limited.configure(p);
        limited.expect("turning multi-line", "|abcdef");
    }

    /** Each edit of a keyboard is a key, through the older calls and the newer. */
    private static void keys() throws Exception {
        TextAttribute attribute = new TextAttribute();
        Fixture f = new Fixture();
        f.ic.commitText("x", 1, attribute);
        f.expect("a committed letter", "key:x change:x|x");
        f.ic.deleteSurroundingTextInCodePoints(1, 0);
        f.expect("a deletion by code points", "key:Backspace|x");
        f.ic.commitText("\n", 1, attribute);
        f.expect("a committed line break", "key:Enter submit:x|x");
        f.field.onKeyDown(0, key(0x1F600, false));
        f.field.onKeyDown(0, key(0x80000000 | '\u00b4', false));
        f.expect("a pair and a dead key", "key:\ud83d\ude00|x");

        Fixture word = new Fixture();
        word.field.setValue("hello", word.field.count);
        word.ic.setComposingRegion(0, 5);
        word.ic.setComposingText("hell", 1);
        word.expect("a deletion in a word taken back", "key:Backspace change:hell|hell");
        word.ic.setComposingText("help", 1, attribute);
        word.ic.setComposingText("helps", 1, attribute);
        word.expect("a letter in it", "change:help key:s change:helps|helps");

        Fixture emoji = new Fixture();
        emoji.ic.setComposingText("\ud83d\ude00", 1);
        emoji.expect("a composed emoji", "key:\ud83d\ude00 change:\ud83d\ude00|\ud83d\ude00");
    }

    /** A read-only field takes no keys and no pastes, but its text selects. */
    private static void readonly() throws Exception {
        Props p = new Props();
        p.readonly = p.pasteReport = true;
        Fixture f = new Fixture(p);
        f.field.setValue("a", f.field.count);
        f.field.onKeyDown(29, key('a', false));
        f.field.onKeyDown(KeyEvent.KEYCODE_DEL, key(0, false));
        f.field.onTextContextMenuItem(android.R.id.paste);
        f.expect("read-only", "|a");
        check("read-only pastes", f.field.systemPastes, 0);
        check("read-only selects", f.field.isTextSelectable(), true);
        p.readonly = false;
        f.configure(p);
        check("editable again", f.field.getKeyListener() != null, true);
    }

    /** A mounted decimal field takes the decimal separator of the language it changes to. */
    private static void numberLanguage() throws Exception {
        Props p = new Props();
        p.keyboard = Protocol.KEYBOARD_DECIMAL;
        Fixture f = new Fixture(p);
        for (String language : new String[] {"en-US", "pt-BR", "en-US"}) {
            f.field.setTextLocale(java.util.Locale.forLanguageTag(language));
            f.configure(p);
            String accepted = new String(((NumberKeys) f.field.getKeyListener()).getAcceptedChars());
            check("decimal points in " + language, accepted, "0123456789." + (language.equals("pt-BR") ? "," : ""));
        }
    }

    private static void pastes() throws Exception {
        for (boolean listens : new boolean[] {true, false}) {
            Props p = new Props();
            Fixture f = new Fixture(p);
            f.pastes = listens;
            f.field.onTextContextMenuItem(android.R.id.paste);
            check("a paste goes in", f.field.systemPastes, 1);
            p.pasteReport = true;
            f.configure(p);
            f.field.onTextContextMenuItem(android.R.id.paste);
            check("a paste only reported, listening " + listens, f.field.systemPastes, 1);
            f.expect("pastes", (listens ? "paste:clip paste:clip" : "") + "|");
        }
    }

    /** What the app sets and takes back is the theme's again. */
    private static void reset() throws Exception {
        Props p = new Props();
        Fixture f = new Fixture(p);
        Object cursor = f.field.getTextCursorDrawable(), handle = f.field.getTextSelectHandle();
        int highlight = f.field.highlightColor;
        p.placeholder = p.caret = p.highlight = 0x112233ff;
        p.autofill = "username";
        p.masked = p.readonly = true;
        f.configure(p);
        check("hint", f.field.hintColor, 0xff112233);
        check("hints", String.join(",", f.field.autofillHints), "username");
        p.masked = false;
        f.configure(p);
        check("a read-only field's bullets", f.field.getTransformationMethod() instanceof android.text.method.PasswordTransformationMethod, false);
        f.configure(new Props());
        check("hint reset", f.field.hintColor, f.field.THEME_HINT);
        check("cursor reset", f.field.getTextCursorDrawable() == cursor, true);
        check("highlight reset", f.field.highlightColor, highlight);
        check("handle reset", f.field.getTextSelectHandle() == handle, true);
        check("autofill reset", f.field.autofillHints == null, true);
    }

    /** Changing or clearing the caret color of a focused field updates the cached cursor drawable in place (#7497). */
    private static void focusedCaretColor() throws Exception {
        // 1. Custom color -> new custom color -> cleared (theme) -> custom color again, all while focused after first draw.
        Drawable theme = new Drawable() {
            @Override public int getIntrinsicWidth() { return 5; }
            @Override public int getIntrinsicHeight() { return 19; }
            @Override public boolean getPadding(Rect padding) { padding.set(1, 2, 1, 2); return true; }
        };
        android.widget.EditText.nextThemeCursor = theme;
        try {
            Props p = new Props();
            p.caret = 0x112233ff;
            Fixture f = new Fixture(p);
            Drawable installed = f.field.getTextCursorDrawable();
            Canvas c = new Canvas();

            f.field.drawCursor(c);
            check("initial custom caret color", c.lastColor, 0xff112233);
            check("initial custom caret width", installed.getIntrinsicWidth(), 2);

            int invBefore = f.field.invalidations;
            int visBefore = f.field.cursorVisibleChanges;
            p.caret = 0x445566ff;
            f.configure(p);
            check("same cursor instance after color change", f.field.getTextCursorDrawable() == installed, true);
            check("invalidated after color change", f.field.invalidations > invBefore, true);
            check("blink refreshed while focused", f.field.cursorVisible && f.field.cursorVisibleChanges > visBefore, true);
            f.field.drawCursor(c);
            check("updated custom caret color", c.lastColor, 0xff445566);

            // Clearing the caret color restores the system theme cursor (bounds and metrics included).
            p.caret = 0;
            f.configure(p);
            check("same cursor instance after clear", f.field.getTextCursorDrawable() == installed, true);
            check("theme width restored", installed.getIntrinsicWidth(), 5);
            check("theme height restored", installed.getIntrinsicHeight(), 19);
            Rect pad = new Rect();
            check("theme padding restored", installed.getPadding(pad) && pad.top == 2 && pad.bottom == 2, true);
            f.field.drawCursor(c);
            check("theme cursor drawn after clear", c.lastDrawable == theme, true);
            check("theme cursor got bounds", theme.getBounds().bottom > theme.getBounds().top, true);

            // Re-applying a custom color after clearing updates the same cached cursor again, including density width.
            p.caret = 0x778899ff;
            p.density = 2f;
            f.configure(p);
            check("custom width follows density", installed.getIntrinsicWidth(), 4);
            f.field.drawCursor(c);
            check("re-applied custom caret color", c.lastColor, 0xff778899);

            // Changing caret color while hideCaret is true keeps the cursor hidden.
            p.hideCaret = true;
            f.configure(p);
            check("cursor hidden", f.field.cursorVisible, false);
            p.caret = 0xaabbccff;
            f.configure(p);
            check("cursor stays hidden on color change", f.field.cursorVisible, false);
            f.field.drawCursor(c);
            check("hidden cursor color still updated", c.lastColor, 0xffaabbcc);
        } finally {
            android.widget.EditText.nextThemeCursor = null;
        }

        // 2. Starting with theme cursor (0), drawing first, then setting a custom color while focused.
        Props p = new Props();
        Fixture f = new Fixture(p);
        Canvas c = new Canvas();
        f.field.drawCursor(c);
        check("theme cursor drawn first", c.lastDrawable == f.field.initialThemeCursor, true);
        p.caret = 0xcc3300ff;
        f.configure(p);
        f.field.drawCursor(c);
        check("custom color after theme draw", c.lastColor, 0xffcc3300);

        // 3. A theme with @null textCursorDrawable falls back to getCurrentTextColor() when caretColor == 0.
        android.widget.EditText.nextThemeCursorNull = true;
        try {
            Fixture nf = new Fixture(new Props());
            Canvas fc = new Canvas();
            nf.field.textColor = 0xff334455;
            nf.field.drawCursor(fc);
            check("null theme cursor draws current text color", fc.lastColor, 0xff334455);
        } finally {
            android.widget.EditText.nextThemeCursorNull = false;
        }
    }
}
