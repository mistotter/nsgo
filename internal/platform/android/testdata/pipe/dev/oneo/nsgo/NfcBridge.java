package dev.oneo.nsgo;

import android.app.Activity;
import android.content.Context;
import java.io.DataInputStream;
import java.util.function.Supplier;

/** NFC that takes its commands and answers none. */
final class NfcBridge {
    interface Writer { void write(int kind, byte[] payload); }

    NfcBridge(Context context, Supplier<Activity> activity, Writer out) {}

    void message(DataInputStream in) {}

    void closeAll() {}
}
