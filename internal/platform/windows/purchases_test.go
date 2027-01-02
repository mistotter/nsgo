//go:build windows

package windows

import (
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"unsafe"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/internal/driver"
	"github.com/nsgo-dev/nsgo/internal/engine"
)

func purchaseTestWindow(t *testing.T, hwnd uintptr) (*window, func() []driver.Event) {
	t.Helper()
	var mu sync.Mutex
	var events []driver.Event
	eng := engine.Start(noopPlatform{}, func(*core.Scope) core.Node { return core.View{} }, engine.Options{
		Event: func(_ uint32, ev driver.Event) {
			if ev.Kind == driver.EventPurchase || ev.Kind == driver.EventPurchaseUpdate {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			}
		},
	})
	t.Cleanup(eng.Close)
	return &window{engine: eng, hwnd: hwnd}, func() []driver.Event {
		mu.Lock()
		defer mu.Unlock()
		return append([]driver.Event(nil), events...)
	}
}

func TestWindowsPurchasesUnpackagedFallback(t *testing.T) {
	oldPackaged := storeIsPackaged
	storeIsPackaged = func() bool { return false }
	defer func() { storeIsPackaged = oldPackaged }()

	oldFactory := storeActivationFactory
	storeActivationFactory = func(string, *guid) *comObject {
		t.Fatal("activated WinRT StoreContext in unpackaged app")
		return nil
	}
	defer func() { storeActivationFactory = oldFactory }()

	w, events := purchaseTestWindow(t, 0x1234)
	for i, req := range []*driver.PurchaseRequest{
		{Command: driver.PurchaseProducts, IDs: []string{"9NBLGGH42CFD"}},
		{Command: driver.PurchaseBuy, Product: "9NBLGGH42CFD", Quantity: 1},
		{Command: driver.PurchaseEntitlements},
		{Command: driver.PurchaseSync},
		{Command: driver.PurchaseManageSubscriptions},
		{Command: driver.PurchaseRefund, Transaction: "tx-1"},
		{Command: driver.PurchaseSubscriptionStatus, GroupID: "pro"},
	} {
		w.handlePurchase(&driver.MountItem{Kind: driver.ItemPurchase, Count: uint32(i + 1), Payload: req})
	}

	got := events()
	if len(got) != 7 {
		t.Fatalf("events = %d, want 7", len(got))
	}
	for i, ev := range got {
		ans, _ := ev.Data.(*driver.PurchaseAnswer)
		if ans == nil || ans.Error != driver.PurchasesUnavailable {
			t.Errorf("cmd %d: ans = %+v, want PurchasesUnavailable", i, ans)
		}
	}
}

func TestWindowsPurchasesManageSubscriptionsAndRefund(t *testing.T) {
	oldPackaged := storeIsPackaged
	storeIsPackaged = func() bool { return true }
	defer func() { storeIsPackaged = oldPackaged }()

	var openedURL string
	openOK := true
	oldOpen := storeOpenManageSubscriptionsURL
	storeOpenManageSubscriptionsURL = func(_ *window, u string) bool {
		openedURL = u
		return openOK
	}
	defer func() { storeOpenManageSubscriptionsURL = oldOpen }()

	w, events := purchaseTestWindow(t, 0x1234)
	w.handlePurchase(&driver.MountItem{Kind: driver.ItemPurchase, Count: 1, Payload: &driver.PurchaseRequest{Command: driver.PurchaseManageSubscriptions}})
	openOK = false
	w.handlePurchase(&driver.MountItem{Kind: driver.ItemPurchase, Count: 2, Payload: &driver.PurchaseRequest{Command: driver.PurchaseManageSubscriptions}})
	w.handlePurchase(&driver.MountItem{Kind: driver.ItemPurchase, Count: 3, Payload: &driver.PurchaseRequest{Command: driver.PurchaseRefund, Transaction: "tx-1"}})

	if openedURL != storeManageSubscriptionsURL {
		t.Errorf("openedURL = %q, want %q", openedURL, storeManageSubscriptionsURL)
	}
	got := events()
	if len(got) != 3 {
		t.Fatalf("events = %+v, want 3", got)
	}
	if ans := got[0].Data.(*driver.PurchaseAnswer); ans.Error != "" {
		t.Errorf("manage success: %+v", ans)
	}
	if ans := got[1].Data.(*driver.PurchaseAnswer); ans.Error != driver.PurchaseFailed {
		t.Errorf("manage failure: %+v", ans)
	}
	if ans := got[2].Data.(*driver.PurchaseAnswer); ans.Error != driver.PurchasesUnavailable {
		t.Errorf("refund: %+v, want unavailable", ans)
	}
}

type fakeStorePurchaseEnv struct {
	staticsTable, ctxTable, initWinTable, opTable, infoTable, resultTable [128]uintptr
	statics, ctx, initWin, op, info, result                               comObject

	completion *comHandler

	gotHWND          uintptr
	gotProductID     string
	gotFulfillProd   string
	gotFulfillQty    uint32
	purchaseStatus   int32
	purchaseExtHR    int32
	consumableStatus int32
	consumableExtHR  int32

	opReleases    atomic.Int32
	infoReleases  atomic.Int32
	cancels       atomic.Int32
	closes        atomic.Int32
	cancelFiresCB bool
	ctxReleases   atomic.Int32
	unsubscribed  atomic.Int32
}

func newFakeStorePurchaseEnv() *fakeStorePurchaseEnv {
	initStoreGUIDs()
	f := &fakeStorePurchaseEnv{}
	f.statics.vtbl = &f.staticsTable
	f.ctx.vtbl = &f.ctxTable
	f.initWin.vtbl = &f.initWinTable
	f.op.vtbl = &f.opTable
	f.info.vtbl = &f.infoTable
	f.result.vtbl = &f.resultTable
	one := syscall.NewCallback(func(uintptr) uintptr { return 1 })

	f.staticsTable[comAddRef] = one
	f.staticsTable[comRelease] = one
	f.staticsTable[storeContextStaticsGetDefault] = syscall.NewCallback(func(_ uintptr, out **comObject) uintptr {
		*out = &f.ctx
		return sOK
	})

	f.initWinTable[comAddRef] = one
	f.initWinTable[comRelease] = one
	f.initWinTable[initWithWindowInitialize] = syscall.NewCallback(func(_ uintptr, hwnd uintptr) uintptr {
		f.gotHWND = hwnd
		return sOK
	})

	f.ctxTable[comQueryInterface] = syscall.NewCallback(func(_ uintptr, iid *guid, out **comObject) uintptr {
		if *iid == storeGUIDs.initWithWindow {
			*out = &f.initWin
			return sOK
		}
		*out = nil
		return eNoInterface
	})
	f.ctxTable[comAddRef] = one
	f.ctxTable[comRelease] = syscall.NewCallback(func(uintptr) uintptr {
		f.ctxReleases.Add(1)
		return 0
	})
	f.ctxTable[storeContextAddOfflineLicensesChanged] = syscall.NewCallback(func(_ uintptr, _ uintptr, tok *eventToken) uintptr {
		tok.value = 77
		return sOK
	})
	f.ctxTable[storeContextRemoveOfflineLicensesChanged] = syscall.NewCallback(func(_ uintptr, _ uintptr) uintptr {
		f.unsubscribed.Add(1)
		return sOK
	})
	f.ctxTable[storeContextRequestPurchaseAsync] = syscall.NewCallback(func(_ uintptr, storeID uintptr, out **comObject) uintptr {
		f.gotProductID = goHString(storeID)
		*out = &f.op
		return sOK
	})
	f.ctxTable[storeContextReportConsumableFulfillmentAsync] = syscall.NewCallback(func(_ uintptr, prod uintptr, qty uint32, _ uintptr, out **comObject) uintptr {
		f.gotFulfillProd = goHString(prod)
		f.gotFulfillQty = qty
		*out = &f.op
		return sOK
	})

	f.infoTable[comAddRef] = one
	f.infoTable[comRelease] = syscall.NewCallback(func(uintptr) uintptr {
		f.infoReleases.Add(1)
		return 0
	})
	f.infoTable[storeAsyncCancel] = syscall.NewCallback(func(uintptr) uintptr {
		f.cancels.Add(1)
		if f.cancelFiresCB && f.completion != nil {
			syscall.SyscallN(f.completion.vtbl[3], f.completion.ptr(), 0, winHelloAsyncCanceled)
		}
		return sOK
	})
	f.infoTable[storeAsyncClose] = syscall.NewCallback(func(uintptr) uintptr {
		f.closes.Add(1)
		return sOK
	})

	f.opTable[comQueryInterface] = syscall.NewCallback(func(_ uintptr, iid *guid, out **comObject) uintptr {
		if *iid == iidAsyncInfo {
			*out = &f.info
			return sOK
		}
		*out = nil
		return eNoInterface
	})
	f.opTable[comAddRef] = one
	f.opTable[comRelease] = syscall.NewCallback(func(uintptr) uintptr {
		f.opReleases.Add(1)
		return 0
	})
	f.opTable[asyncPutCompleted] = syscall.NewCallback(func(_ uintptr, h *comHandler) uintptr {
		f.completion = h
		handlerAddRef(h)
		return sOK
	})
	f.opTable[asyncGetResults] = syscall.NewCallback(func(_ uintptr, out **comObject) uintptr {
		*out = &f.result
		return sOK
	})

	f.resultTable[comAddRef] = one
	f.resultTable[comRelease] = one
	f.resultTable[storePurchaseResultStatus] = syscall.NewCallback(func(_ uintptr, out *int32) uintptr {
		*out = f.purchaseStatus
		return sOK
	})
	f.resultTable[storePurchaseResultExtendedError] = syscall.NewCallback(func(_ uintptr, out *int32) uintptr {
		*out = f.purchaseExtHR
		return sOK
	})
	f.resultTable[storeConsumableResultExtendedError] = syscall.NewCallback(func(_ uintptr, out *int32) uintptr {
		*out = f.consumableExtHR
		return sOK
	})
	return f
}

func (f *fakeStorePurchaseEnv) complete(status uintptr) {
	if f.completion != nil {
		h := f.completion
		f.completion = nil
		syscall.SyscallN(h.vtbl[3], h.ptr(), 0, status)
		handlerRelease(h)
	}
}

func TestWindowsPurchasesBuyInitializeWithWindowAndCloseCancel(t *testing.T) {
	f := newFakeStorePurchaseEnv()
	f.purchaseStatus = storePurchaseSucceeded

	oldPackaged := storeIsPackaged
	oldAPI := storeAPIAvailable
	oldFactory := storeActivationFactory
	storeIsPackaged = func() bool { return true }
	storeAPIAvailable = func() bool { return true }
	storeActivationFactory = func(name string, iid *guid) *comObject {
		if name == storeContextClass && *iid == storeGUIDs.contextStatics {
			return &f.statics
		}
		return nil
	}
	defer func() {
		storeIsPackaged = oldPackaged
		storeAPIAvailable = oldAPI
		storeActivationFactory = oldFactory
	}()

	const fakeHWND uintptr = 0xCAFE
	w, events := purchaseTestWindow(t, fakeHWND)
	w.handlePurchase(&driver.MountItem{
		Kind:  driver.ItemPurchase,
		Count: 10,
		Payload: &driver.PurchaseRequest{
			Command:  driver.PurchaseBuy,
			Product:  "9NBLGGH42CFD",
			Quantity: 1,
		},
	})
	if f.gotHWND != fakeHWND {
		t.Fatalf("IInitializeWithWindow HWND = 0x%x, want 0x%x", f.gotHWND, fakeHWND)
	}
	if f.gotProductID != "9NBLGGH42CFD" {
		t.Fatalf("RequestPurchaseAsync product = %q, want 9NBLGGH42CFD", f.gotProductID)
	}

	f.complete(asyncStatusCompleted)
	w.runTasks()

	got := events()
	if len(got) != 1 || got[0].Count != 10 {
		t.Fatalf("events = %+v", got)
	}
	ans := got[0].Data.(*driver.PurchaseAnswer)
	if ans.Error != "" || ans.Transaction == nil || ans.Transaction.ProductID != "9NBLGGH42CFD" || !ans.Transaction.Verified {
		t.Fatalf("buy answer = %+v", ans)
	}

	// Finish durable transaction succeeds once, then returns PurchaseNotFound.
	w.handlePurchase(&driver.MountItem{
		Kind:    driver.ItemPurchase,
		Count:   11,
		Payload: &driver.PurchaseRequest{Command: driver.PurchaseFinish, Transaction: ans.Transaction.ID},
	})
	w.handlePurchase(&driver.MountItem{
		Kind:    driver.ItemPurchase,
		Count:   12,
		Payload: &driver.PurchaseRequest{Command: driver.PurchaseFinish, Transaction: ans.Transaction.ID},
	})
	got = events()
	if len(got) != 3 {
		t.Fatalf("events = %+v, want 3", got)
	}
	if got[1].Data.(*driver.PurchaseAnswer).Error != "" {
		t.Errorf("first finish = %+v", got[1].Data)
	}
	if got[2].Data.(*driver.PurchaseAnswer).Error != driver.PurchaseNotFound {
		t.Errorf("second finish = %+v, want notFound", got[2].Data)
	}

	// Start another purchase and destroy the window before completion.
	f.cancelFiresCB = true
	w.handlePurchase(&driver.MountItem{
		Kind:    driver.ItemPurchase,
		Count:   13,
		Payload: &driver.PurchaseRequest{Command: driver.PurchaseBuy, Product: "9NBLGGH42CFD", Quantity: 1},
	})
	endWindowPurchases(w)
	if f.cancels.Load() != 1 || f.ctxReleases.Load() != 1 || f.unsubscribed.Load() != 1 {
		t.Fatalf("teardown: cancels=%d ctxReleases=%d unsubscribed=%d", f.cancels.Load(), f.ctxReleases.Load(), f.unsubscribed.Load())
	}
	// Late completion must not crash or dispatch.
	f.complete(asyncStatusCompleted)
	w.runTasks()
	if len(events()) != 3 {
		t.Fatalf("closed window received late events: %+v", events())
	}
}

func TestWindowsStoreHStringIterable(t *testing.T) {
	initStoreGUIDs()
	it := newHStringIterable([]string{"Durable", "Consumable"})
	defer it.release()

	var qi unsafe.Pointer
	if hr := hstringIterableQueryInterface(it, &storeGUIDs.iterableHString, &qi); hr != sOK || qi == nil {
		t.Fatalf("QI IIterable<HSTRING> = 0x%x, %p", hr, qi)
	}
	hstringIterableRelease(it)

	var iterPtr unsafe.Pointer
	if hr := hstringIterableFirst(it, &iterPtr); hr != sOK || iterPtr == nil {
		t.Fatalf("First = 0x%x, %p", hr, iterPtr)
	}
	iter := (*hstringIterator)(iterPtr)
	defer hstringIteratorRelease(iter)

	var got []string
	for {
		var has byte
		hstringIteratorHasCurrent(iter, &has)
		if has == 0 {
			break
		}
		var h uintptr
		if hr := hstringIteratorCurrent(iter, &h); hr != sOK {
			t.Fatalf("Current = 0x%x", hr)
		}
		got = append(got, goHString(h))
		deleteHString(h)
		var moved byte
		hstringIteratorMoveNext(iter, &moved)
	}
	if len(got) != 2 || got[0] != "Durable" || got[1] != "Consumable" {
		t.Fatalf("iterated = %v, want [Durable Consumable]", got)
	}
}
