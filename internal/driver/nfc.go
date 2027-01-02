package driver

// nfcStream bridges package nfc to the Android Java runtime's NfcAdapter /
// HostApduService outside any single view.
var nfcStream serviceBridge

// SendNFC sends package nfc's binary command to the Android runtime once it
// has connected.
func SendNFC(msg []byte) {
	nfcStream.commands.push(msg)
}

// ConnectNFC connects the Android backend's command sender for package nfc,
// draining any commands that waited. Passing nil disconnects it.
func ConnectNFC(send func([]byte)) {
	nfcStream.commands.set(send)
}

// NFCConnected reports whether an Android NFC bridge is connected.
func NFCConnected() bool {
	return nfcStream.commands.connected()
}

// HearNFC registers package nfc's handler for binary reports coming from the
// Android runtime. The handler must not block the pipe reader goroutine.
func HearNFC(fn func([]byte)) {
	nfcStream.reports.set(fn)
}

// ReportNFC hands package nfc a binary report from the Android runtime.
func ReportNFC(report []byte) {
	nfcStream.reports.push(report)
}
