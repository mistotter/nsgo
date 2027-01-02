//go:build windows

package windows

import (
	"encoding/json"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// In-app purchases on Windows through WinRT's Windows.Services.Store.StoreContext.
//
// Desktop Win32 apps running from an MSIX package obtain StoreContext via
// IStoreContextStatics::GetDefault and bind it to their top-level HWND through
// IInitializeWithWindow::Initialize before presenting purchase UI. Unpackaged
// executables (without MSIX package identity) report Env.CanPurchase false and
// answer PurchasesUnavailable cleanly without crashing.
//
// All WinRT vtable code in this file links only when core enables purchases
// through driver.PurchaseEnabler (services_enabled.go).

const (
	// IInitializeWithWindow inherits directly from IUnknown (slots 0..2).
	initWithWindowInitialize = 3

	// IStoreContextStatics (after IInspectable's 6 slots).
	storeContextStaticsGetDefault = 6

	// IStoreContext.
	storeContextAddOfflineLicensesChanged        = 7
	storeContextRemoveOfflineLicensesChanged     = 8
	storeContextGetAppLicenseAsync               = 11
	storeContextGetStoreProductsAsync            = 13
	storeContextGetAssociatedStoreProductsAsync  = 14
	storeContextGetUserCollectionAsync           = 16
	storeContextReportConsumableFulfillmentAsync = 18
	storeContextRequestPurchaseAsync             = 21
	storeContextRequestPurchaseWithPropsAsync    = 22

	// IStoreContext5.
	storeContext5RequestPurchaseByOfferTokenAsync = 8

	// IStoreProductQueryResult.
	storeQueryResultProducts      = 6
	storeQueryResultExtendedError = 7

	// IStoreProduct.
	storeProductStoreID         = 6
	storeProductTitle           = 8
	storeProductDescription     = 9
	storeProductKind            = 10
	storeProductSkus            = 15
	storeProductIsInUserColl    = 16
	storeProductPrice           = 17
	storeProductExtendedJSON    = 18
	storeProductInAppOfferToken = 23

	// IStoreSku.
	storeSkuStoreID         = 6
	storeSkuPrice           = 15
	storeSkuExtendedJSON    = 16
	storeSkuIsInUserColl    = 17
	storeSkuCollectionData  = 19
	storeSkuIsSubscription  = 23
	storeSkuSubscriptionInf = 24

	// IStorePrice.
	storePriceFormattedBase       = 6
	storePriceFormatted           = 7
	storePriceCurrencyCode        = 10
	storePriceFormattedRecurrence = 11

	// IStoreSubscriptionInfo.
	storeSubBillingPeriod     = 6
	storeSubBillingPeriodUnit = 7
	storeSubHasTrialPeriod    = 8
	storeSubTrialPeriod       = 9
	storeSubTrialPeriodUnit   = 10

	// IStoreCollectionData.
	storeCollIsTrial      = 6
	storeCollAcquiredDate = 9
	storeCollStartDate    = 10
	storeCollEndDate      = 11
	storeCollExtendedJSON = 13

	// IStoreAppLicense.
	storeAppLicenseAddOnLicenses = 11

	// IStoreLicense.
	storeLicenseSkuStoreID      = 6
	storeLicenseIsActive        = 7
	storeLicenseExpirationDate  = 8
	storeLicenseExtendedJSON    = 9
	storeLicenseInAppOfferToken = 10

	// IStorePurchaseResult.
	storePurchaseResultStatus        = 6
	storePurchaseResultExtendedError = 7

	// IStoreConsumableResult.
	storeConsumableResultStatus        = 6
	storeConsumableResultExtendedError = 9

	// IStorePurchasePropertiesFactory & IStorePurchaseProperties.
	storePurchasePropsCreate          = 6
	storePurchasePropsSetExtendedJSON = 9

	// IAsyncInfo.
	storeAsyncCancel = 9
	storeAsyncClose  = 10
)

// storeGUIDs initializes WinRT Store IIDs lazily so minimal apps that never
// enable purchases do not parse them at startup.
var (
	storeGUIDsOnce sync.Once
	storeGUIDs     struct {
		initWithWindow      guid
		contextStatics      guid
		context             guid
		context5            guid
		purchasePropsFact   guid
		iterableHString     guid
		iteratorHString     guid
		iterableKVPProduct  guid
		iterableKVPLicense  guid
		productQueryDone    guid
		purchaseDone        guid
		appLicenseDone      guid
		consumableDone      guid
		offlineLicensesChgd guid
	}

	winPurchaseState storePurchaseTracker

	// Test seams (swapped in purchases_test.go for fake COM tests).
	storeIsPackaged   = packaged
	storeAPIAvailable = func() bool {
		return combase.Load() == nil &&
			roGetActivationFactory.Find() == nil &&
			windowsCreateString.Find() == nil &&
			windowsDeleteString.Find() == nil &&
			windowsGetStringRawBuffer.Find() == nil
	}
	storeActivationFactory = func(name string, iid *guid) *comObject {
		if !storeAPIAvailable() {
			return nil
		}
		return activationFactory(name, iid)
	}
	storeOpenManageSubscriptionsURL = func(w *window, u string) bool {
		return w.shellOpenURL(u)
	}
)

func initStoreGUIDs() {
	storeGUIDsOnce.Do(func() {
		storeGUIDs.initWithWindow = parseGUID(storeIIDInitializeWithWindow)
		storeGUIDs.contextStatics = parseGUID(storeIIDContextStatics)
		storeGUIDs.context = parseGUID(storeIIDContext)
		storeGUIDs.context5 = parseGUID(storeIIDContext5)
		storeGUIDs.purchasePropsFact = parseGUID(storeIIDPurchasePropertiesFactory)
		storeGUIDs.iterableHString = parseGUID(storeIIDIterableHString)
		storeGUIDs.iteratorHString = parseGUID(storeIIDIteratorHString)
		storeGUIDs.iterableKVPProduct = parseGUID(storeIIDIterableKVPProduct)
		storeGUIDs.iterableKVPLicense = parseGUID(storeIIDIterableKVPLicense)
		storeGUIDs.productQueryDone = parseGUID(storeIIDProductQueryCompleted)
		storeGUIDs.purchaseDone = parseGUID(storeIIDPurchaseCompleted)
		storeGUIDs.appLicenseDone = parseGUID(storeIIDAppLicenseCompleted)
		storeGUIDs.consumableDone = parseGUID(storeIIDConsumableCompleted)
		storeGUIDs.offlineLicensesChgd = parseGUID(storeIIDOfflineLicensesChanged)
	})
}

// storeWindowState holds per-window StoreContext ownership and license change
// registration.
type storeWindowState struct {
	ctx             *comObject
	hwnd            uintptr
	hasOfflineToken bool
	offlineToken    eventToken
}

func (w *window) purchaseAnswer(id uint32, ans *driver.PurchaseAnswer) {
	if !w.destroying && !w.purchasesClosed && w.engine != nil {
		w.engine.Dispatch(driver.Event{Kind: driver.EventPurchase, Count: id, Data: ans})
	}
}

func (w *window) purchasePostAnswer(id uint32, ans *driver.PurchaseAnswer) {
	w.post(func() {
		w.purchaseAnswer(id, ans)
	})
}

func (w *window) purchasePostUpdate(tr driver.Transaction) {
	w.post(func() {
		if !w.destroying && !w.purchasesClosed && w.engine != nil {
			cp := tr
			w.engine.Dispatch(driver.Event{Kind: driver.EventPurchaseUpdate, Data: &cp})
		}
	})
}

// endWindowPurchases cancels every in-flight Windows Store async operation
// belonging to w and releases its StoreContext and OfflineLicensesChanged
// subscription on window close.
func endWindowPurchases(w *window) {
	w.purchasesClosed = true
	winPurchaseState.cancelOwner(w)
	if st := w.store; st != nil {
		if st.ctx != nil && st.hasOfflineToken {
			st.ctx.call(storeContextRemoveOfflineLicensesChanged, u64Args(uint64(st.offlineToken.value))...)
			st.hasOfflineToken = false
		}
		st.ctx.release()
		st.ctx = nil
		w.store = nil
	}
}

func releaseStoreAsync(op, asyncInfo *comObject, cancel bool) {
	if asyncInfo != nil {
		if cancel {
			asyncInfo.call(storeAsyncCancel)
		}
		asyncInfo.call(storeAsyncClose)
		asyncInfo.release()
	}
	op.release()
}

// ensureStoreContext obtains or reuses w's StoreContext, binding it to
// w.owner() via IInitializeWithWindow::Initialize when an HWND is available.
func (w *window) ensureStoreContext(requireHWND bool) (*comObject, *driver.PurchaseAnswer) {
	initStoreGUIDs()
	if !storeIsPackaged() || !storeAPIAvailable() {
		return nil, &driver.PurchaseAnswer{Error: driver.PurchasesUnavailable}
	}
	owner := w.owner()
	if requireHWND && owner == 0 {
		return nil, &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: "no window handle for Microsoft Store UI"}
	}
	comApartment()
	if w.store == nil {
		w.store = &storeWindowState{}
	}
	if w.store.ctx == nil {
		statics := storeActivationFactory(storeContextClass, &storeGUIDs.contextStatics)
		if statics == nil {
			return nil, &driver.PurchaseAnswer{Error: driver.PurchasesUnavailable}
		}
		var ctx *comObject
		hr := statics.call(storeContextStaticsGetDefault, uintptr(unsafe.Pointer(&ctx)))
		statics.release()
		if failed(hr) || ctx == nil {
			if hr == 0 {
				return nil, &driver.PurchaseAnswer{Error: driver.PurchasesUnavailable}
			}
			return nil, storeHResultAnswer("StoreContext.GetDefault", uint32(hr))
		}
		w.store.ctx = ctx
		w.subscribeStoreLicenseUpdates(ctx)
	}
	if owner != 0 && w.store.hwnd != owner {
		if hr := initStoreContextWindow(w.store.ctx, owner); failed(hr) {
			if requireHWND {
				return nil, storeHResultAnswer("IInitializeWithWindow.Initialize", uint32(hr))
			}
		} else {
			w.store.hwnd = owner
		}
	}
	return w.store.ctx, nil
}

func initStoreContextWindow(ctx *comObject, hwnd uintptr) uintptr {
	initWin := ctx.query(&storeGUIDs.initWithWindow)
	if initWin == nil {
		return uintptr(storeHRNoInterface)
	}
	defer initWin.release()
	return initWin.call(initWithWindowInitialize, hwnd)
}

func (w *window) subscribeStoreLicenseUpdates(ctx *comObject) {
	if w.store == nil || w.store.hasOfflineToken {
		return
	}
	h := newHandler(&storeGUIDs.offlineLicensesChgd, func(_ uintptr, _ unsafe.Pointer) {
		w.post(func() {
			if w.destroying || w.purchasesClosed {
				return
			}
			w.refreshEntitlementsAndNotify()
		})
	})
	h.agile = true
	var tok eventToken
	hr := ctx.call(storeContextAddOfflineLicensesChanged, h.ptr(), uintptr(unsafe.Pointer(&tok)))
	h.release()
	if !failed(hr) {
		w.store.hasOfflineToken = true
		w.store.offlineToken = tok
	}
}

// enableStoreUpdates subscribes to OfflineLicensesChanged on w when packaged so
// background license changes reach core.OnPurchaseUpdate even before the first
// purchase request.
func (w *window) enableStoreUpdates() {
	if w == nil || w.destroying || w.purchasesClosed || !storeIsPackaged() || !storeAPIAvailable() {
		return
	}
	w.ensureStoreContext(false)
}

// handlePurchase dispatches driver.ItemPurchase through Windows.Services.Store.
func (w *window) handlePurchase(it *driver.MountItem) {
	if w.destroying || w.purchasesClosed {
		return
	}
	req := it.Purchase()
	if req == nil {
		w.purchaseAnswer(it.Count, &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: "missing purchase request"})
		return
	}
	switch req.Command {
	case driver.PurchaseProducts:
		w.storeProducts(it.Count, req.IDs)
	case driver.PurchaseBuy:
		w.storeBuy(it.Count, req)
	case driver.PurchaseFinish:
		w.storeFinish(it.Count, req.Transaction)
	case driver.PurchaseEntitlements:
		w.storeEntitlements(it.Count)
	case driver.PurchaseSync:
		w.storeSync(it.Count)
	case driver.PurchaseManageSubscriptions:
		w.storeManageSubscriptions(it.Count)
	case driver.PurchaseRefund:
		// Microsoft Store exposes no in-app refund request sheet.
		w.purchaseAnswer(it.Count, &driver.PurchaseAnswer{Error: driver.PurchasesUnavailable})
	case driver.PurchaseSubscriptionStatus:
		w.storeSubscriptionStatus(it.Count, req.GroupID)
	default:
		w.purchaseAnswer(it.Count, &driver.PurchaseAnswer{Error: driver.PurchasesUnavailable})
	}
}

func (w *window) storeProducts(id uint32, ids []string) {
	ctx, errAns := w.ensureStoreContext(false)
	if errAns != nil {
		w.purchaseAnswer(id, errAns)
		return
	}
	w.runProductQuery(ctx, storeAddonProductKinds, ids, func(raw []storeRawProduct, errAns *driver.PurchaseAnswer) {
		if errAns != nil {
			w.purchaseAnswer(id, errAns)
			return
		}
		products, matched := storeMatchRequestedProducts(ids, raw)
		for i, m := range matched {
			winPurchaseState.recordProduct(m, products[i].ID)
		}
		missing := storeUnmatchedIDs(ids, matched)
		if len(missing) == 0 {
			w.purchaseAnswer(id, &driver.PurchaseAnswer{Products: products})
			return
		}
		// Some requested IDs may be InAppOfferTokens rather than 12-char StoreIds;
		// query associated add-ons so apps using offer tokens still resolve products.
		w.runAssociatedProductsQuery(ctx, storeAddonProductKinds, func(assoc []storeRawProduct, assocErr *driver.PurchaseAnswer) {
			if assocErr == nil && len(assoc) > 0 {
				combined := append(append([]storeRawProduct(nil), raw...), assoc...)
				products, matched = storeMatchRequestedProducts(ids, combined)
				for i, m := range matched {
					winPurchaseState.recordProduct(m, products[i].ID)
				}
			}
			w.purchaseAnswer(id, &driver.PurchaseAnswer{Products: products})
		})
	})
}

func (w *window) storeBuy(id uint32, req *driver.PurchaseRequest) {
	ctx, errAns := w.ensureStoreContext(true)
	if errAns != nil {
		w.purchaseAnswer(id, errAns)
		return
	}
	storeID := req.Product
	productType := driver.ProductNonConsumable
	if meta, ok := winPurchaseState.lookupProduct(req.Product); ok {
		storeID = meta.storeID
		productType = meta.productType
	}
	qty := max(req.Quantity, 1)

	var op *comObject
	var hr uintptr
	var callName string

	if req.Offer != nil && req.Offer.ID != "" {
		props := createStorePurchaseProperties(req.Offer.ID)
		if props != nil {
			hID := hstring(storeID)
			callName = "RequestPurchaseWithPurchasePropertiesAsync"
			hr = ctx.call(storeContextRequestPurchaseWithPropsAsync, hID, props.ptr(), uintptr(unsafe.Pointer(&op)))
			deleteHString(hID)
			props.release()
		}
	}
	if op == nil && hr == 0 {
		if !storeLooksLikeStoreID(storeID) {
			if ctx5 := ctx.query(&storeGUIDs.context5); ctx5 != nil {
				hToken := hstring(storeID)
				callName = "RequestPurchaseByInAppOfferTokenAsync"
				hr = ctx5.call(storeContext5RequestPurchaseByOfferTokenAsync, hToken, uintptr(unsafe.Pointer(&op)))
				deleteHString(hToken)
				ctx5.release()
			}
		}
	}
	if op == nil && hr == 0 {
		hID := hstring(storeID)
		callName = "RequestPurchaseAsync"
		hr = ctx.call(storeContextRequestPurchaseAsync, hID, uintptr(unsafe.Pointer(&op)))
		deleteHString(hID)
	}
	if failed(hr) || op == nil {
		if hr == 0 {
			w.purchaseAnswer(id, &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: callName + " returned nil operation"})
			return
		}
		w.purchaseAnswer(id, storeHResultAnswer(callName, uint32(hr)))
		return
	}

	w.awaitAsync(op, &storeGUIDs.purchaseDone, func(status uintptr, errHR uintptr) {
		if status == winHelloAsyncCanceled {
			w.purchasePostAnswer(id, &driver.PurchaseAnswer{Error: driver.PurchaseCancelled})
			return
		}
		if status != asyncStatusCompleted {
			if errHR != 0 {
				w.purchasePostAnswer(id, storeHResultAnswer(callName, uint32(errHR)))
			} else {
				w.purchasePostAnswer(id, &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: callName + " failed"})
			}
			return
		}
		var result *comObject
		if rhr := op.call(asyncGetResults, uintptr(unsafe.Pointer(&result))); failed(rhr) || result == nil {
			w.purchasePostAnswer(id, storeHResultAnswer(callName+" GetResults", uint32(rhr)))
			return
		}
		var pStatus int32
		var extHR int32
		result.call(storePurchaseResultStatus, uintptr(unsafe.Pointer(&pStatus)))
		result.call(storePurchaseResultExtendedError, uintptr(unsafe.Pointer(&extHR)))
		result.release()

		if pStatus != storePurchaseSucceeded {
			w.purchasePostAnswer(id, storePurchaseResultAnswer(pStatus, uint32(extHR), nil))
			return
		}

		trackingBytes, trackingStr := newStoreTrackingUUID()
		tx := driver.Transaction{
			ID:           trackingStr,
			OriginalID:   trackingStr,
			ProductID:    req.Product,
			ProductType:  productType,
			PurchaseDate: time.Now().UTC(),
			Quantity:     qty,
			AccountToken: req.AccountToken,
			Environment:  "Production",
			Verified:     true,
		}
		winPurchaseState.addUnfinished(pendingStoreTx{
			id:          tx.ID,
			storeID:     storeID,
			productID:   req.Product,
			productType: productType,
			quantity:    uint32(qty),
			trackingID:  trackingBytes,
		})
		w.purchasePostAnswer(id, storePurchaseResultAnswer(pStatus, uint32(extHR), &tx))
	})
}

func (w *window) storeFinish(id uint32, txID string) {
	pending, ok := winPurchaseState.beginFinish(txID)
	if !ok {
		w.purchaseAnswer(id, &driver.PurchaseAnswer{Error: driver.PurchaseNotFound})
		return
	}
	if pending.productType != driver.ProductConsumable {
		// Microsoft Store durables and subscriptions require no separate
		// fulfillment RPC; clear the unfinished entry and succeed.
		winPurchaseState.commitFinish(txID)
		w.purchaseAnswer(id, &driver.PurchaseAnswer{})
		return
	}
	ctx, errAns := w.ensureStoreContext(false)
	if errAns != nil {
		winPurchaseState.abortFinish(txID)
		w.purchaseAnswer(id, errAns)
		return
	}
	hProd := hstring(pending.storeID)
	var op *comObject
	var trackingGUID guid
	copy((*[16]byte)(unsafe.Pointer(&trackingGUID))[:], pending.trackingID[:])
	hr := ctx.callGUID(
		storeContextReportConsumableFulfillmentAsync,
		trackingGUID,
		[]uintptr{hProd, uintptr(pending.quantity)},
		uintptr(unsafe.Pointer(&op)),
	)
	deleteHString(hProd)
	if failed(hr) || op == nil {
		winPurchaseState.abortFinish(txID)
		if hr == 0 {
			w.purchaseAnswer(id, &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: "ReportConsumableFulfillmentAsync returned nil operation"})
			return
		}
		w.purchaseAnswer(id, storeHResultAnswer("ReportConsumableFulfillmentAsync", uint32(hr)))
		return
	}

	w.awaitAsync(op, &storeGUIDs.consumableDone, func(status uintptr, errHR uintptr) {
		if status == winHelloAsyncCanceled {
			winPurchaseState.abortFinish(txID)
			w.purchasePostAnswer(id, &driver.PurchaseAnswer{Error: driver.PurchaseCancelled})
			return
		}
		if status != asyncStatusCompleted {
			winPurchaseState.abortFinish(txID)
			if errHR != 0 {
				w.purchasePostAnswer(id, storeHResultAnswer("ReportConsumableFulfillmentAsync", uint32(errHR)))
			} else {
				w.purchasePostAnswer(id, &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: "consumable fulfillment failed"})
			}
			return
		}
		var result *comObject
		if rhr := op.call(asyncGetResults, uintptr(unsafe.Pointer(&result))); failed(rhr) || result == nil {
			winPurchaseState.abortFinish(txID)
			w.purchasePostAnswer(id, storeHResultAnswer("ReportConsumableFulfillmentAsync GetResults", uint32(rhr)))
			return
		}
		var cStatus int32
		var extHR int32
		result.call(storeConsumableResultStatus, uintptr(unsafe.Pointer(&cStatus)))
		result.call(storeConsumableResultExtendedError, uintptr(unsafe.Pointer(&extHR)))
		result.release()

		ans, retryable := storeConsumableResultAnswer(cStatus, uint32(extHR))
		if ans.Error == "" || !retryable {
			winPurchaseState.commitFinish(txID)
		} else {
			winPurchaseState.abortFinish(txID)
		}
		w.purchasePostAnswer(id, ans)
	})
}

func (w *window) storeEntitlements(id uint32) {
	ctx, errAns := w.ensureStoreContext(false)
	if errAns != nil {
		w.purchaseAnswer(id, errAns)
		return
	}
	w.queryLicensesAndCollection(ctx, storeDurableProductKinds, func(licenses []storeRawLicense, coll []storeRawProduct, errAns *driver.PurchaseAnswer) {
		if errAns != nil {
			w.purchaseAnswer(id, errAns)
			return
		}
		txs := storeBuildEntitlements(licenses, coll, winPurchaseState.preferredIDMap())
		winPurchaseState.diffEntitlements(txs)
		w.purchaseAnswer(id, &driver.PurchaseAnswer{Transactions: txs})
	})
}

func (w *window) storeSync(id uint32) {
	ctx, errAns := w.ensureStoreContext(false)
	if errAns != nil {
		w.purchaseAnswer(id, errAns)
		return
	}
	w.queryLicensesAndCollection(ctx, storeAddonProductKinds, func(licenses []storeRawLicense, coll []storeRawProduct, errAns *driver.PurchaseAnswer) {
		if errAns != nil {
			w.purchaseAnswer(id, errAns)
			return
		}
		txs := storeBuildEntitlements(licenses, coll, winPurchaseState.preferredIDMap())
		for _, changed := range winPurchaseState.diffEntitlements(txs) {
			w.purchasePostUpdate(changed)
		}
		w.purchaseAnswer(id, &driver.PurchaseAnswer{})
	})
}

func (w *window) storeManageSubscriptions(id uint32) {
	if !storeIsPackaged() {
		w.purchaseAnswer(id, &driver.PurchaseAnswer{Error: driver.PurchasesUnavailable})
		return
	}
	if storeOpenManageSubscriptionsURL(w, storeManageSubscriptionsURL) {
		w.purchaseAnswer(id, &driver.PurchaseAnswer{})
		return
	}
	w.purchaseAnswer(id, &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: "could not open Microsoft Store subscriptions page"})
}

func (w *window) storeSubscriptionStatus(id uint32, groupID string) {
	ctx, errAns := w.ensureStoreContext(false)
	if errAns != nil {
		w.purchaseAnswer(id, errAns)
		return
	}
	w.queryLicensesAndCollection(ctx, storeDurableProductKinds, func(licenses []storeRawLicense, coll []storeRawProduct, errAns *driver.PurchaseAnswer) {
		if errAns != nil {
			w.purchaseAnswer(id, errAns)
			return
		}
		statuses := storeBuildSubscriptionStatuses(groupID, licenses, coll, winPurchaseState.preferredIDMap())
		w.purchaseAnswer(id, &driver.PurchaseAnswer{SubscriptionStatuses: statuses})
	})
}

func (w *window) refreshEntitlementsAndNotify() {
	ctx, errAns := w.ensureStoreContext(false)
	if errAns != nil {
		return
	}
	w.queryLicensesAndCollection(ctx, storeDurableProductKinds, func(licenses []storeRawLicense, coll []storeRawProduct, errAns *driver.PurchaseAnswer) {
		if errAns != nil {
			return
		}
		txs := storeBuildEntitlements(licenses, coll, winPurchaseState.preferredIDMap())
		for _, changed := range winPurchaseState.diffEntitlements(txs) {
			w.purchasePostUpdate(changed)
		}
	})
}

// queryLicensesAndCollection runs GetAppLicenseAsync followed by
// GetUserCollectionAsync on ctx and delivers the merged raw snapshots on w's
// UI thread.
func (w *window) queryLicensesAndCollection(ctx *comObject, productKinds []string, done func([]storeRawLicense, []storeRawProduct, *driver.PurchaseAnswer)) {
	var licOp *comObject
	hr := ctx.call(storeContextGetAppLicenseAsync, uintptr(unsafe.Pointer(&licOp)))
	if failed(hr) || licOp == nil {
		if hr == 0 {
			done(nil, nil, &driver.PurchaseAnswer{Error: driver.PurchasesUnavailable})
			return
		}
		done(nil, nil, storeHResultAnswer("GetAppLicenseAsync", uint32(hr)))
		return
	}
	w.awaitAsync(licOp, &storeGUIDs.appLicenseDone, func(status uintptr, errHR uintptr) {
		if status == winHelloAsyncCanceled {
			w.post(func() { done(nil, nil, &driver.PurchaseAnswer{Error: driver.PurchaseCancelled}) })
			return
		}
		if status != asyncStatusCompleted {
			ans := &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: "GetAppLicenseAsync failed"}
			if errHR != 0 {
				ans = storeHResultAnswer("GetAppLicenseAsync", uint32(errHR))
			}
			w.post(func() { done(nil, nil, ans) })
			return
		}
		var appLicense *comObject
		if rhr := licOp.call(asyncGetResults, uintptr(unsafe.Pointer(&appLicense))); failed(rhr) || appLicense == nil {
			ans := storeHResultAnswer("GetAppLicenseAsync GetResults", uint32(rhr))
			w.post(func() { done(nil, nil, ans) })
			return
		}
		licenses := readStoreAppLicenseAddOns(appLicense)
		appLicense.release()

		w.post(func() {
			if w.destroying || w.purchasesClosed {
				return
			}
			w.runUserCollectionQuery(ctx, productKinds, func(coll []storeRawProduct, collErr *driver.PurchaseAnswer) {
				if collErr != nil {
					// If we already retrieved valid add-on licenses but user
					// collection failed with a non-unavailable transient error,
					// still report the error unless licenses exist and the
					// failure was simply empty/not-found.
					if len(licenses) > 0 && collErr.Error == driver.PurchaseFailed {
						done(licenses, nil, nil)
						return
					}
					done(nil, nil, collErr)
					return
				}
				done(licenses, coll, nil)
			})
		})
	})
}

func (w *window) runProductQuery(ctx *comObject, kinds, ids []string, done func([]storeRawProduct, *driver.PurchaseAnswer)) {
	kindIter := newHStringIterable(kinds)
	idIter := newHStringIterable(ids)
	var op *comObject
	hr := ctx.call(storeContextGetStoreProductsAsync, kindIter.ptr(), idIter.ptr(), uintptr(unsafe.Pointer(&op)))
	kindIter.release()
	idIter.release()
	w.finishProductQueryOp("GetStoreProductsAsync", op, hr, done)
}

func (w *window) runAssociatedProductsQuery(ctx *comObject, kinds []string, done func([]storeRawProduct, *driver.PurchaseAnswer)) {
	kindIter := newHStringIterable(kinds)
	var op *comObject
	hr := ctx.call(storeContextGetAssociatedStoreProductsAsync, kindIter.ptr(), uintptr(unsafe.Pointer(&op)))
	kindIter.release()
	w.finishProductQueryOp("GetAssociatedStoreProductsAsync", op, hr, done)
}

func (w *window) runUserCollectionQuery(ctx *comObject, kinds []string, done func([]storeRawProduct, *driver.PurchaseAnswer)) {
	kindIter := newHStringIterable(kinds)
	var op *comObject
	hr := ctx.call(storeContextGetUserCollectionAsync, kindIter.ptr(), uintptr(unsafe.Pointer(&op)))
	kindIter.release()
	w.finishProductQueryOp("GetUserCollectionAsync", op, hr, done)
}

func (w *window) finishProductQueryOp(what string, op *comObject, hr uintptr, done func([]storeRawProduct, *driver.PurchaseAnswer)) {
	if failed(hr) || op == nil {
		if hr == 0 {
			done(nil, &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: what + " returned nil operation"})
			return
		}
		done(nil, storeHResultAnswer(what, uint32(hr)))
		return
	}
	w.awaitAsync(op, &storeGUIDs.productQueryDone, func(status uintptr, errHR uintptr) {
		if status == winHelloAsyncCanceled {
			w.post(func() { done(nil, &driver.PurchaseAnswer{Error: driver.PurchaseCancelled}) })
			return
		}
		if status != asyncStatusCompleted {
			ans := &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: what + " failed"}
			if errHR != 0 {
				ans = storeHResultAnswer(what, uint32(errHR))
			}
			w.post(func() { done(nil, ans) })
			return
		}
		var result *comObject
		if rhr := op.call(asyncGetResults, uintptr(unsafe.Pointer(&result))); failed(rhr) || result == nil {
			ans := storeHResultAnswer(what+" GetResults", uint32(rhr))
			w.post(func() { done(nil, ans) })
			return
		}
		var extHR int32
		result.call(storeQueryResultExtendedError, uintptr(unsafe.Pointer(&extHR)))
		if failed(uintptr(extHR)) {
			result.release()
			ans := storeHResultAnswer(what, uint32(extHR))
			w.post(func() { done(nil, ans) })
			return
		}
		raw := readStoreProductQueryResult(result)
		result.release()
		w.post(func() {
			if w.destroying || w.purchasesClosed {
				return
			}
			done(raw, nil)
		})
	})
}

// awaitAsync registers a one-shot agile completion handler on op, tracks it
// under w for teardown cancellation, and releases op and its IAsyncInfo once
// fn returns.
func (w *window) awaitAsync(op *comObject, handlerIID *guid, fn func(status uintptr, errHR uintptr)) {
	asyncInfo := op.query(&iidAsyncInfo)
	run := &storeAsyncRun{
		owner:  w,
		cancel: func() { releaseStoreAsync(op, asyncInfo, true) },
	}
	winPurchaseState.addRun(run)

	completed := newHandler(handlerIID, func(_ uintptr, status unsafe.Pointer) {
		if !winPurchaseState.claimRun(run) {
			return
		}
		st := uintptr(status)
		var errHR uintptr
		if st == winHelloAsyncError {
			errHR = asyncErrorCode(op)
		}
		fn(st, errHR)
		releaseStoreAsync(op, asyncInfo, false)
	})
	completed.agile = true
	hr := op.call(asyncPutCompleted, completed.ptr())
	completed.release()
	if failed(hr) && winPurchaseState.claimRun(run) {
		releaseStoreAsync(op, asyncInfo, true)
		fn(winHelloAsyncError, hr)
	}
}

func createStorePurchaseProperties(offerID string) *comObject {
	factory := storeActivationFactory(storePurchasePropertiesClass, &storeGUIDs.purchasePropsFact)
	if factory == nil {
		return nil
	}
	defer factory.release()
	hName := hstring("")
	var props *comObject
	hr := factory.call(storePurchasePropsCreate, hName, uintptr(unsafe.Pointer(&props)))
	deleteHString(hName)
	if failed(hr) || props == nil {
		return nil
	}
	payload, err := json.Marshal(map[string]string{"devOfferId": offerID})
	if err == nil {
		hJSON := hstring(string(payload))
		props.call(storePurchasePropsSetExtendedJSON, hJSON)
		deleteHString(hJSON)
	}
	return props
}

func readCOMHString(obj *comObject, slot int) string {
	var h uintptr
	if failed(obj.call(slot, uintptr(unsafe.Pointer(&h)))) || h == 0 {
		return ""
	}
	defer deleteHString(h)
	return goHString(h)
}

func readCOMBool(obj *comObject, slot int) bool {
	var b byte
	if failed(obj.call(slot, uintptr(unsafe.Pointer(&b)))) {
		return false
	}
	return b != 0
}

func readStoreProductQueryResult(result *comObject) []storeRawProduct {
	var productsMap *comObject
	if failed(result.call(storeQueryResultProducts, uintptr(unsafe.Pointer(&productsMap)))) || productsMap == nil {
		return nil
	}
	defer productsMap.release()

	iterable := productsMap.query(&storeGUIDs.iterableKVPProduct)
	if iterable == nil {
		return nil
	}
	defer iterable.release()

	var iter *comObject
	if failed(iterable.call(iterableFirst, uintptr(unsafe.Pointer(&iter)))) || iter == nil {
		return nil
	}
	defer iter.release()

	var out []storeRawProduct
	for {
		var has byte
		if failed(iter.call(iteratorHasCur, uintptr(unsafe.Pointer(&has)))) || has == 0 {
			break
		}
		var pair *comObject
		if !failed(iter.call(iteratorCurrent, uintptr(unsafe.Pointer(&pair)))) && pair != nil {
			var prod *comObject
			if !failed(pair.call(kvpValue, uintptr(unsafe.Pointer(&prod)))) && prod != nil {
				out = append(out, readStoreProduct(prod))
				prod.release()
			}
			pair.release()
		}
		var moved byte
		if failed(iter.call(iteratorMoveNext, uintptr(unsafe.Pointer(&moved)))) || moved == 0 {
			break
		}
	}
	return out
}

func readStoreProduct(prod *comObject) storeRawProduct {
	raw := storeRawProduct{
		StoreID:            readCOMHString(prod, storeProductStoreID),
		Title:              readCOMHString(prod, storeProductTitle),
		Description:        readCOMHString(prod, storeProductDescription),
		ProductKind:        readCOMHString(prod, storeProductKind),
		IsInUserCollection: readCOMBool(prod, storeProductIsInUserColl),
		ExtendedJSON:       readCOMHString(prod, storeProductExtendedJSON),
		InAppOfferToken:    readCOMHString(prod, storeProductInAppOfferToken),
	}
	var price *comObject
	if !failed(prod.call(storeProductPrice, uintptr(unsafe.Pointer(&price)))) && price != nil {
		readStorePriceInto(price, &raw)
		price.release()
	}
	var skus *comObject
	if !failed(prod.call(storeProductSkus, uintptr(unsafe.Pointer(&skus)))) && skus != nil {
		var n uint32
		if !failed(skus.call(vectorViewSize, uintptr(unsafe.Pointer(&n)))) && n > 0 {
			// Prefer the first SKU that is in the user's collection (for
			// entitlements) or marked as a subscription, falling back to SKU 0.
			var chosen *comObject
			for i := range n {
				var sku *comObject
				if failed(skus.call(vectorViewGetAt, uintptr(i), uintptr(unsafe.Pointer(&sku)))) || sku == nil {
					continue
				}
				if chosen == nil {
					chosen = sku
					continue
				}
				if readCOMBool(sku, storeSkuIsInUserColl) || (!readCOMBool(chosen, storeSkuIsSubscription) && readCOMBool(sku, storeSkuIsSubscription)) {
					chosen.release()
					chosen = sku
					continue
				}
				sku.release()
			}
			if chosen != nil {
				readStoreSkuInto(chosen, &raw)
				chosen.release()
			}
		}
		skus.release()
	}
	return raw
}

func readStorePriceInto(price *comObject, raw *storeRawProduct) {
	if s := readCOMHString(price, storePriceFormattedBase); s != "" && raw.FormattedBasePrice == "" {
		raw.FormattedBasePrice = s
	}
	if s := readCOMHString(price, storePriceFormatted); s != "" && raw.FormattedPrice == "" {
		raw.FormattedPrice = s
	}
	if s := readCOMHString(price, storePriceCurrencyCode); s != "" && raw.CurrencyCode == "" {
		raw.CurrencyCode = s
	}
	if s := readCOMHString(price, storePriceFormattedRecurrence); s != "" && raw.FormattedRecurrencePrice == "" {
		raw.FormattedRecurrencePrice = s
	}
}

func readStoreSkuInto(sku *comObject, raw *storeRawProduct) {
	raw.SkuStoreID = readCOMHString(sku, storeSkuStoreID)
	if raw.ExtendedJSON == "" {
		raw.ExtendedJSON = readCOMHString(sku, storeSkuExtendedJSON)
	}
	if readCOMBool(sku, storeSkuIsInUserColl) {
		raw.IsInUserCollection = true
	}
	var price *comObject
	if !failed(sku.call(storeSkuPrice, uintptr(unsafe.Pointer(&price)))) && price != nil {
		readStorePriceInto(price, raw)
		price.release()
	}
	if readCOMBool(sku, storeSkuIsSubscription) {
		raw.IsSubscription = true
		var sub *comObject
		if !failed(sku.call(storeSkuSubscriptionInf, uintptr(unsafe.Pointer(&sub)))) && sub != nil {
			var period uint32
			var unit int32
			if !failed(sub.call(storeSubBillingPeriod, uintptr(unsafe.Pointer(&period)))) &&
				!failed(sub.call(storeSubBillingPeriodUnit, uintptr(unsafe.Pointer(&unit)))) {
				raw.HasBillingPeriod = true
				raw.BillingPeriod = period
				raw.BillingPeriodUnit = unit
			}
			if readCOMBool(sub, storeSubHasTrialPeriod) {
				var tPeriod uint32
				var tUnit int32
				if !failed(sub.call(storeSubTrialPeriod, uintptr(unsafe.Pointer(&tPeriod)))) &&
					!failed(sub.call(storeSubTrialPeriodUnit, uintptr(unsafe.Pointer(&tUnit)))) {
					raw.HasTrialPeriod = true
					raw.TrialPeriod = tPeriod
					raw.TrialPeriodUnit = tUnit
				}
			}
			sub.release()
		}
	}
	var coll *comObject
	if !failed(sku.call(storeSkuCollectionData, uintptr(unsafe.Pointer(&coll)))) && coll != nil {
		raw.CollectionIsTrial = readCOMBool(coll, storeCollIsTrial)
		coll.call(storeCollAcquiredDate, uintptr(unsafe.Pointer(&raw.CollectionAcquired)))
		coll.call(storeCollStartDate, uintptr(unsafe.Pointer(&raw.CollectionStart)))
		coll.call(storeCollEndDate, uintptr(unsafe.Pointer(&raw.CollectionEnd)))
		raw.CollectionExtendedJSON = readCOMHString(coll, storeCollExtendedJSON)
		coll.release()
	}
}

func readStoreAppLicenseAddOns(appLicense *comObject) []storeRawLicense {
	var addOns *comObject
	if failed(appLicense.call(storeAppLicenseAddOnLicenses, uintptr(unsafe.Pointer(&addOns)))) || addOns == nil {
		return nil
	}
	defer addOns.release()

	iterable := addOns.query(&storeGUIDs.iterableKVPLicense)
	if iterable == nil {
		return nil
	}
	defer iterable.release()

	var iter *comObject
	if failed(iterable.call(iterableFirst, uintptr(unsafe.Pointer(&iter)))) || iter == nil {
		return nil
	}
	defer iter.release()

	var out []storeRawLicense
	for {
		var has byte
		if failed(iter.call(iteratorHasCur, uintptr(unsafe.Pointer(&has)))) || has == 0 {
			break
		}
		var pair *comObject
		if !failed(iter.call(iteratorCurrent, uintptr(unsafe.Pointer(&pair)))) && pair != nil {
			var lic *comObject
			if !failed(pair.call(kvpValue, uintptr(unsafe.Pointer(&lic)))) && lic != nil {
				var exp int64
				lic.call(storeLicenseExpirationDate, uintptr(unsafe.Pointer(&exp)))
				out = append(out, storeRawLicense{
					SkuStoreID:      readCOMHString(lic, storeLicenseSkuStoreID),
					IsActive:        readCOMBool(lic, storeLicenseIsActive),
					ExpirationDate:  exp,
					ExtendedJSON:    readCOMHString(lic, storeLicenseExtendedJSON),
					InAppOfferToken: readCOMHString(lic, storeLicenseInAppOfferToken),
				})
				lic.release()
			}
			pair.release()
		}
		var moved byte
		if failed(iter.call(iteratorMoveNext, uintptr(unsafe.Pointer(&moved)))) || moved == 0 {
			break
		}
	}
	return out
}

// hstringIterable implements WinRT's IIterable<HSTRING> in pure Go so
// IStoreContext product and collection queries accept Go string slices without
// a C++/WinRT vector.
type hstringIterable struct {
	vtbl  *[7]uintptr
	refs  int32
	items []string
}

type hstringIterator struct {
	vtbl  *[10]uintptr
	refs  int32
	items []string
	index int
}

var (
	hstringVtblsOnce    sync.Once
	hstringIterableVtbl [7]uintptr
	hstringIteratorVtbl [10]uintptr

	hstringCollectionsMu sync.Mutex
	hstringIterables     = map[*hstringIterable]struct{}{}
	hstringIterators     = map[*hstringIterator]struct{}{}
)

func ensureHStringVtbls() {
	initStoreGUIDs()
	hstringVtblsOnce.Do(func() {
		hstringIterableVtbl = [7]uintptr{
			syscall.NewCallback(hstringIterableQueryInterface),
			syscall.NewCallback(hstringIterableAddRef),
			syscall.NewCallback(hstringIterableRelease),
			syscall.NewCallback(inspectableGetIids),
			syscall.NewCallback(inspectableGetRuntimeClassName),
			syscall.NewCallback(inspectableGetTrustLevel),
			syscall.NewCallback(hstringIterableFirst),
		}
		hstringIteratorVtbl = [10]uintptr{
			syscall.NewCallback(hstringIteratorQueryInterface),
			syscall.NewCallback(hstringIteratorAddRef),
			syscall.NewCallback(hstringIteratorRelease),
			syscall.NewCallback(inspectableGetIids),
			syscall.NewCallback(inspectableGetRuntimeClassName),
			syscall.NewCallback(inspectableGetTrustLevel),
			syscall.NewCallback(hstringIteratorCurrent),
			syscall.NewCallback(hstringIteratorHasCurrent),
			syscall.NewCallback(hstringIteratorMoveNext),
			syscall.NewCallback(hstringIteratorGetMany),
		}
	})
}

func newHStringIterable(items []string) *hstringIterable {
	ensureHStringVtbls()
	copied := append([]string(nil), items...)
	s := &hstringIterable{vtbl: &hstringIterableVtbl, refs: 1, items: copied}
	hstringCollectionsMu.Lock()
	hstringIterables[s] = struct{}{}
	hstringCollectionsMu.Unlock()
	return s
}

func (s *hstringIterable) ptr() uintptr { return uintptr(unsafe.Pointer(s)) }
func (s *hstringIterable) release()     { hstringIterableRelease(s) }

func hstringIterableQueryInterface(s *hstringIterable, iid *guid, out *unsafe.Pointer) uintptr {
	if *iid == iidUnknown || *iid == iidInspectable || *iid == storeGUIDs.iterableHString || *iid == iidAgileObject {
		*out = unsafe.Pointer(s)
		hstringIterableAddRef(s)
		return sOK
	}
	*out = nil
	return eNoInterface
}

func hstringIterableAddRef(s *hstringIterable) uintptr {
	hstringCollectionsMu.Lock()
	defer hstringCollectionsMu.Unlock()
	s.refs++
	return uintptr(s.refs)
}

func hstringIterableRelease(s *hstringIterable) uintptr {
	hstringCollectionsMu.Lock()
	s.refs--
	refs := s.refs
	if refs == 0 {
		delete(hstringIterables, s)
		s.items = nil
	}
	hstringCollectionsMu.Unlock()
	return uintptr(refs)
}

func hstringIterableFirst(s *hstringIterable, out *unsafe.Pointer) uintptr {
	hstringCollectionsMu.Lock()
	copied := append([]string(nil), s.items...)
	it := &hstringIterator{vtbl: &hstringIteratorVtbl, refs: 1, items: copied}
	hstringIterators[it] = struct{}{}
	hstringCollectionsMu.Unlock()
	*out = unsafe.Pointer(it)
	return sOK
}

func hstringIteratorQueryInterface(it *hstringIterator, iid *guid, out *unsafe.Pointer) uintptr {
	if *iid == iidUnknown || *iid == iidInspectable || *iid == storeGUIDs.iteratorHString || *iid == iidAgileObject {
		*out = unsafe.Pointer(it)
		hstringIteratorAddRef(it)
		return sOK
	}
	*out = nil
	return eNoInterface
}

func hstringIteratorAddRef(it *hstringIterator) uintptr {
	hstringCollectionsMu.Lock()
	defer hstringCollectionsMu.Unlock()
	it.refs++
	return uintptr(it.refs)
}

func hstringIteratorRelease(it *hstringIterator) uintptr {
	hstringCollectionsMu.Lock()
	it.refs--
	refs := it.refs
	if refs == 0 {
		delete(hstringIterators, it)
		it.items = nil
	}
	hstringCollectionsMu.Unlock()
	return uintptr(refs)
}

func hstringIteratorCurrent(it *hstringIterator, out *uintptr) uintptr {
	hstringCollectionsMu.Lock()
	if it.index >= len(it.items) {
		hstringCollectionsMu.Unlock()
		*out = 0
		return eBounds
	}
	val := it.items[it.index]
	hstringCollectionsMu.Unlock()
	*out = hstring(val)
	return sOK
}

func hstringIteratorHasCurrent(it *hstringIterator, out *byte) uintptr {
	hstringCollectionsMu.Lock()
	has := it.index < len(it.items)
	hstringCollectionsMu.Unlock()
	if has {
		*out = 1
	} else {
		*out = 0
	}
	return sOK
}

func hstringIteratorMoveNext(it *hstringIterator, out *byte) uintptr {
	hstringCollectionsMu.Lock()
	if it.index < len(it.items) {
		it.index++
	}
	has := it.index < len(it.items)
	hstringCollectionsMu.Unlock()
	if has {
		*out = 1
	} else {
		*out = 0
	}
	return sOK
}

func hstringIteratorGetMany(it *hstringIterator, capacity uint32, dst unsafe.Pointer, actual *uint32) uintptr {
	hstringCollectionsMu.Lock()
	avail := len(it.items) - it.index
	n := min(int(capacity), avail)
	var batch []string
	if n > 0 && dst != nil {
		batch = append([]string(nil), it.items[it.index:it.index+n]...)
		it.index += n
	} else {
		n = 0
	}
	hstringCollectionsMu.Unlock()
	if n > 0 {
		out := unsafe.Slice((*uintptr)(dst), n)
		for i, s := range batch {
			out[i] = hstring(s)
		}
	}
	if actual != nil {
		*actual = uint32(n)
	}
	return sOK
}
