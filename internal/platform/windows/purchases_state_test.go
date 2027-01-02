package windows

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

func TestWindowsStoreWinRTParameterizedIIDs(t *testing.T) {
	// WinRT parameterized interface IID namespace: 11f47ad5-7b73-42c0-abae-878b1e16adee (RFC 4122 UUIDv5).
	ns, err := hex.DecodeString("11f47ad57b7342c0abae878b1e16adee")
	if err != nil {
		t.Fatal(err)
	}
	derive := func(sig string) string {
		h := sha1.New()
		h.Write(ns)
		h.Write([]byte(sig))
		sum := h.Sum(nil)
		sum[6] = (sum[6] & 0x0f) | 0x50
		sum[8] = (sum[8] & 0x3f) | 0x80
		return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
	}

	kvpProduct := fmt.Sprintf("pinterface({02b51929-c1c4-4a7e-8940-0312b5c18500};string;rc(Windows.Services.Store.StoreProduct;{%s}))", storeIIDProduct)
	kvpLicense := fmt.Sprintf("pinterface({02b51929-c1c4-4a7e-8940-0312b5c18500};string;rc(Windows.Services.Store.StoreLicense;{%s}))", storeIIDLicense)

	for _, tc := range []struct {
		name, sig, want string
	}{
		{
			"IIterable<HSTRING>",
			"pinterface({faa585ea-6214-4217-afda-7f46de5869b3};string)",
			storeIIDIterableHString,
		},
		{
			"IIterator<HSTRING>",
			"pinterface({6a79e863-4300-459a-9966-cbb660963ee1};string)",
			storeIIDIteratorHString,
		},
		{
			"IIterable<IKeyValuePair<HSTRING, StoreProduct>>",
			"pinterface({faa585ea-6214-4217-afda-7f46de5869b3};" + kvpProduct + ")",
			storeIIDIterableKVPProduct,
		},
		{
			"IIterable<IKeyValuePair<HSTRING, StoreLicense>>",
			"pinterface({faa585ea-6214-4217-afda-7f46de5869b3};" + kvpLicense + ")",
			storeIIDIterableKVPLicense,
		},
		{
			"IAsyncOperationCompletedHandler<StoreProductQueryResult>",
			fmt.Sprintf("pinterface({fcdcf02c-e5d8-4478-915a-4d90b74b83a5};rc(Windows.Services.Store.StoreProductQueryResult;{%s}))", storeIIDProductQueryResult),
			storeIIDProductQueryCompleted,
		},
		{
			"IAsyncOperationCompletedHandler<StorePurchaseResult>",
			fmt.Sprintf("pinterface({fcdcf02c-e5d8-4478-915a-4d90b74b83a5};rc(Windows.Services.Store.StorePurchaseResult;{%s}))", storeIIDPurchaseResult),
			storeIIDPurchaseCompleted,
		},
		{
			"IAsyncOperationCompletedHandler<StoreAppLicense>",
			fmt.Sprintf("pinterface({fcdcf02c-e5d8-4478-915a-4d90b74b83a5};rc(Windows.Services.Store.StoreAppLicense;{%s}))", storeIIDAppLicense),
			storeIIDAppLicenseCompleted,
		},
		{
			"IAsyncOperationCompletedHandler<StoreConsumableResult>",
			fmt.Sprintf("pinterface({fcdcf02c-e5d8-4478-915a-4d90b74b83a5};rc(Windows.Services.Store.StoreConsumableResult;{%s}))", storeIIDConsumableResult),
			storeIIDConsumableCompleted,
		},
		{
			"ITypedEventHandler<StoreContext, IInspectable>",
			fmt.Sprintf("pinterface({9de1c534-6ae1-11e0-84e1-18a905bcc53f};rc(Windows.Services.Store.StoreContext;{%s});cinterface(IInspectable))", storeIIDContext),
			storeIIDOfflineLicensesChanged,
		},
	} {
		if got := derive(tc.sig); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestWindowsStoreWinRTTime(t *testing.T) {
	if !storeWinRTTime(0).IsZero() {
		t.Error("zero universal time should be zero time.Time")
	}
	if !storeWinRTTime(-1).IsZero() {
		t.Error("negative universal time should be zero time.Time")
	}
	if !storeWinRTTime(2650467743990000000).IsZero() {
		t.Error("year-9999 non-expiring sentinel should be zero time.Time")
	}
	// 1970-01-01T00:00:00Z
	if got := storeWinRTTime(winRTUnixEpochTicks); !got.Equal(time.Unix(0, 0).UTC()) {
		t.Errorf("unix epoch = %v, want 1970-01-01Z", got)
	}
	// 2026-06-15T12:30:00Z
	want := time.Date(2026, 6, 15, 12, 30, 0, 0, time.UTC)
	ticks := winRTUnixEpochTicks + want.Unix()*10_000_000
	if got := storeWinRTTime(ticks); !got.Equal(want) {
		t.Errorf("2026-06-15 = %v, want %v", got, want)
	}
}

func TestWindowsStorePriceAndProductMapping(t *testing.T) {
	for _, tc := range []struct {
		formatted, jsonData, want string
	}{
		{"$4.99", "", "4.99"},
		{"€4,99", "", "4.99"},
		{"1 234,50 €", "", "1234.50"},
		{"$1,234.56", "", "1234.56"},
		{"1.234,56 €", "", "1234.56"},
		{"¥160", "", "160"},
		{"Free", "", "0"},
		{"$4.99", `{"ListPrice":4.99}`, "4.99"},
		{"$9.99", `{"DisplaySkuAvailabilities":[{"Availabilities":[{"OrderManagementData":{"Price":{"ListPrice":9.99}}}]}]}`, "9.99"},
		{"", "", ""},
	} {
		if got := storeNumericPrice(tc.formatted, tc.jsonData); got != tc.want {
			t.Errorf("storeNumericPrice(%q, %q) = %q, want %q", tc.formatted, tc.jsonData, got, tc.want)
		}
	}

	subRaw := storeRawProduct{
		StoreID:           "9NBLGGH42SUB",
		InAppOfferToken:   "pro.monthly",
		ProductKind:       "Durable",
		Title:             "Pro Monthly",
		Description:       "All features",
		FormattedPrice:    "$4.99",
		CurrencyCode:      "USD",
		IsSubscription:    true,
		HasBillingPeriod:  true,
		BillingPeriod:     1,
		BillingPeriodUnit: storeDurationMonth,
		HasTrialPeriod:    true,
		TrialPeriod:       7,
		TrialPeriodUnit:   storeDurationDay,
	}
	sub := storeBuildProduct(subRaw, "pro.monthly")
	if sub.ID != "pro.monthly" || sub.Type != driver.ProductAutoRenewable || sub.DisplayPrice != "$4.99" || sub.Price != "4.99" || sub.CurrencyCode != "USD" {
		t.Fatalf("unexpected subscription product: %+v", sub)
	}
	if sub.Subscription == nil || sub.Subscription.GroupID != "pro.monthly" ||
		sub.Subscription.Period != (driver.SubscriptionPeriod{Unit: driver.PeriodMonth, Value: 1}) ||
		sub.Subscription.IntroductoryOffer == nil ||
		sub.Subscription.IntroductoryOffer.PaymentMode != driver.OfferFreeTrial ||
		sub.Subscription.IntroductoryOffer.Period != (driver.SubscriptionPeriod{Unit: driver.PeriodDay, Value: 7}) {
		t.Fatalf("unexpected subscription info: %+v", sub.Subscription)
	}

	cons := storeBuildProduct(storeRawProduct{
		StoreID:        "9NBLGGH42CNS",
		ProductKind:    "Consumable",
		Title:          "100 Coins",
		FormattedPrice: "$0.99",
		CurrencyCode:   "USD",
	}, "")
	if cons.ID != "9NBLGGH42CNS" || cons.Type != driver.ProductConsumable || cons.Subscription != nil {
		t.Fatalf("unexpected consumable product: %+v", cons)
	}

	unmanaged := storeBuildProduct(storeRawProduct{
		StoreID:        "9NBLGGH42UCM",
		ProductKind:    "UnmanagedConsumable",
		Title:          "50 Gems",
		FormattedPrice: "$1.99",
		CurrencyCode:   "USD",
	}, "")
	if unmanaged.Type != driver.ProductConsumable {
		t.Fatalf("UnmanagedConsumable mapped to %q, want consumable", unmanaged.Type)
	}

	durable := storeBuildProduct(storeRawProduct{
		StoreID:        "9NBLGGH42DUR",
		ProductKind:    "Durable",
		Title:          "Lifetime Unlock",
		FormattedPrice: "$19.99",
		CurrencyCode:   "USD",
	}, "")
	if durable.Type != driver.ProductNonConsumable || durable.Subscription != nil {
		t.Fatalf("unexpected durable product: %+v", durable)
	}
}

func TestWindowsStoreStatusAndHResultMapping(t *testing.T) {
	tx := &driver.Transaction{ID: "tx-1", ProductID: "9NBLGGH42CFD", Verified: true}

	if ans := storePurchaseResultAnswer(storePurchaseSucceeded, 0, tx); ans.Error != "" || ans.Transaction != tx {
		t.Fatalf("succeeded = %+v", ans)
	}
	if ans := storePurchaseResultAnswer(storePurchaseAlreadyPurchased, 0, nil); ans.Error != driver.PurchaseFailed || ans.Message != "already purchased" {
		t.Fatalf("alreadyPurchased = %+v", ans)
	}
	if ans := storePurchaseResultAnswer(storePurchaseNotPurchased, 0, nil); ans.Error != driver.PurchaseCancelled {
		t.Fatalf("notPurchased(0) = %+v, want cancelled", ans)
	}
	if ans := storePurchaseResultAnswer(storePurchaseNotPurchased, storeHRCancelled, nil); ans.Error != driver.PurchaseCancelled {
		t.Fatalf("notPurchased(ERROR_CANCELLED) = %+v, want cancelled", ans)
	}
	if ans := storePurchaseResultAnswer(storePurchaseNotPurchased, storeHRNoPackage, nil); ans.Error != driver.PurchasesUnavailable {
		t.Fatalf("notPurchased(NO_PACKAGE) = %+v, want unavailable", ans)
	}
	if ans := storePurchaseResultAnswer(storePurchaseNetworkError, 0x80072ee7, nil); ans.Error != driver.PurchaseFailed || ans.Message != "network error (0x80072ee7)" {
		t.Fatalf("networkError = %+v", ans)
	}
	if ans := storePurchaseResultAnswer(storePurchaseServerError, 0x801901f4, nil); ans.Error != driver.PurchaseFailed || ans.Message != "server error (0x801901f4)" {
		t.Fatalf("serverError = %+v", ans)
	}
	if ans := storePurchaseResultAnswer(storePurchaseServerError, storeHRNoLicense, nil); ans.Error != driver.PurchasesUnavailable {
		t.Fatalf("serverError(NO_LICENSE) = %+v, want unavailable", ans)
	}

	// Unpackaged / missing-Store HRESULTs map cleanly to PurchasesUnavailable.
	for _, hr := range []uint32{storeHRNoPackage, storeHRNoLicense, storeHRClassNotReg, storeHRClassNotAvailable, storeHRNotSupported} {
		if ans := storeHResultAnswer("op", hr); ans.Error != driver.PurchasesUnavailable {
			t.Errorf("storeHResultAnswer(0x%08x) = %+v, want unavailable", hr, ans)
		}
	}

	// Consumable fulfillment status mapping.
	if ans, retry := storeConsumableResultAnswer(storeConsumableSucceeded, 0); ans.Error != "" || retry {
		t.Fatalf("consumable succeeded = (%+v, retry=%v)", ans, retry)
	}
	if ans, retry := storeConsumableResultAnswer(storeConsumableInsufficientQuantity, 0); ans.Error != driver.PurchaseFailed || retry {
		t.Fatalf("consumable insufficient = (%+v, retry=%v)", ans, retry)
	}
	if ans, retry := storeConsumableResultAnswer(storeConsumableNetworkError, 0); ans.Error != driver.PurchaseFailed || !retry {
		t.Fatalf("consumable network = (%+v, retry=%v)", ans, retry)
	}
	if ans, retry := storeConsumableResultAnswer(storeConsumableServerError, 0); ans.Error != driver.PurchaseFailed || !retry {
		t.Fatalf("consumable server = (%+v, retry=%v)", ans, retry)
	}
}

func TestWindowsStoreEntitlementsAndSubscriptionStatus(t *testing.T) {
	acq := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	exp := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	acqTicks := winRTUnixEpochTicks + acq.Unix()*10_000_000
	expTicks := winRTUnixEpochTicks + exp.Unix()*10_000_000

	licenses := []storeRawLicense{
		{
			SkuStoreID:      "9NBLGGH42SUB/0010",
			InAppOfferToken: "pro.monthly",
			IsActive:        true,
			ExpirationDate:  expTicks,
			ExtendedJSON:    `{"autoRenew":true}`,
		},
		{
			SkuStoreID:     "9NBLGGH42DUR/0010",
			IsActive:       true,
			ExpirationDate: 2650467743990000000, // year-9999 sentinel
			ExtendedJSON:   `{"skuType":"durable"}`,
		},
		{
			SkuStoreID:      "9NBLGGH42OLD/0010",
			InAppOfferToken: "old.sub",
			IsActive:        false,
			ExpirationDate:  expTicks,
			ExtendedJSON:    `{"recurrenceState":"Canceled"}`,
		},
	}
	collection := []storeRawProduct{
		{
			StoreID:                "9NBLGGH42SUB",
			InAppOfferToken:        "pro.monthly",
			ProductKind:            "Durable",
			IsInUserCollection:     true,
			IsSubscription:         true,
			CollectionIsTrial:      true,
			CollectionAcquired:     acqTicks,
			CollectionEnd:          expTicks,
			CollectionExtendedJSON: `{"autoRenew":true}`,
		},
		{
			StoreID:            "9NBLGGH42CNS",
			ProductKind:        "Consumable",
			IsInUserCollection: true,
		},
	}

	entitlements := storeBuildEntitlements(licenses, collection, nil)
	if len(entitlements) != 2 {
		t.Fatalf("entitlements = %+v, want 2 (active sub + durable; inactive and consumable excluded)", entitlements)
	}
	if entitlements[0].ProductID != "pro.monthly" || entitlements[0].ProductType != driver.ProductAutoRenewable ||
		!entitlements[0].ExpirationDate.Equal(exp) || !entitlements[0].PurchaseDate.Equal(acq) ||
		entitlements[0].Offer == nil || entitlements[0].Offer.PaymentMode != driver.OfferFreeTrial || !entitlements[0].Verified {
		t.Fatalf("subscription entitlement = %+v", entitlements[0])
	}
	if entitlements[1].ProductID != "9NBLGGH42DUR" || entitlements[1].ProductType != driver.ProductNonConsumable ||
		!entitlements[1].ExpirationDate.IsZero() || !entitlements[1].Verified {
		t.Fatalf("durable entitlement = %+v", entitlements[1])
	}

	statuses := storeBuildSubscriptionStatuses("pro.monthly", licenses, collection, nil)
	if len(statuses) != 1 || statuses[0].State != driver.RenewalSubscribed || !statuses[0].WillAutoRenew || !statuses[0].Verified {
		t.Fatalf("active subscription status = %+v", statuses)
	}
	expired := storeBuildSubscriptionStatuses("old.sub", licenses, collection, nil)
	if len(expired) != 1 || expired[0].State != driver.RenewalExpired || expired[0].WillAutoRenew {
		t.Fatalf("expired subscription status = %+v", expired)
	}
	if none := storeBuildSubscriptionStatuses("unknown.group", licenses, collection, nil); len(none) != 0 {
		t.Fatalf("unknown group = %+v, want empty", none)
	}
}

func TestWindowsStorePurchaseTrackerConcurrencyAndLifecycle(t *testing.T) {
	var tr storePurchaseTracker
	raw := storeRawProduct{
		StoreID:         "9NBLGGH42CNS",
		InAppOfferToken: "coins.100",
		ProductKind:     "Consumable",
	}
	tr.recordProduct(raw, "coins.100")
	meta, ok := tr.lookupProduct("coins.100")
	if !ok || meta.storeID != "9NBLGGH42CNS" || meta.productType != driver.ProductConsumable {
		t.Fatalf("lookupProduct = (%+v, %v)", meta, ok)
	}

	guidBytes, id := newStoreTrackingUUID()
	if len(id) != 36 {
		t.Fatalf("tracking UUID = %q, want 36-char UUIDv4", id)
	}
	tr.addUnfinished(pendingStoreTx{
		id:          id,
		storeID:     "9NBLGGH42CNS",
		productID:   "coins.100",
		productType: driver.ProductConsumable,
		quantity:    2,
		trackingID:  guidBytes,
	})

	// Concurrent beginFinish allows only one goroutine to claim the transaction.
	const workers = 8
	var wg sync.WaitGroup
	var wins int
	var mu sync.Mutex
	for range workers {
		wg.Go(func() {
			if _, claimed := tr.beginFinish(id); claimed {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("concurrent beginFinish wins = %d, want 1", wins)
	}

	// Aborting after a transient error allows retry; committing removes it permanently.
	tr.abortFinish(id)
	if _, claimed := tr.beginFinish(id); !claimed {
		t.Fatal("beginFinish failed after abortFinish")
	}
	tr.commitFinish(id)
	if _, claimed := tr.beginFinish(id); claimed {
		t.Fatal("beginFinish succeeded after commitFinish")
	}

	// diffEntitlements emits only new or modified transactions.
	t1 := driver.Transaction{ID: "9NBLGGH42SUB/0010", ProductID: "pro.monthly", Verified: true}
	if diff := tr.diffEntitlements([]driver.Transaction{t1}); !slices.Equal(diff, []driver.Transaction{t1}) {
		t.Fatalf("first diff = %+v", diff)
	}
	if diff := tr.diffEntitlements([]driver.Transaction{t1}); len(diff) != 0 {
		t.Fatalf("unchanged diff = %+v, want empty", diff)
	}
	t1Renewed := t1
	t1Renewed.ExpirationDate = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	if diff := tr.diffEntitlements([]driver.Transaction{t1Renewed}); len(diff) != 1 || !diff[0].ExpirationDate.Equal(t1Renewed.ExpirationDate) {
		t.Fatalf("renewed diff = %+v", diff)
	}

	// cancelOwner is safe when cancel re-entrantly calls claimRun.
	owner := new(int)
	canceled := 0
	var run *storeAsyncRun
	run = &storeAsyncRun{
		owner: owner,
		cancel: func() {
			canceled++
			if tr.claimRun(run) {
				t.Error("claimRun succeeded inside cancelOwner")
			}
		},
	}
	tr.addRun(run)
	tr.cancelOwner(owner)
	if canceled != 1 || tr.activeRunCount() != 0 {
		t.Fatalf("canceled=%d active=%d, want 1 and 0", canceled, tr.activeRunCount())
	}
}
