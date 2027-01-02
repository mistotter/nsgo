package windows

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/nsgo-dev/nsgo/internal/driver"
)

// WinRT Windows.Services.Store runtime classes, IIDs, and enum values.
const (
	storeContextClass            = "Windows.Services.Store.StoreContext"
	storePurchasePropertiesClass = "Windows.Services.Store.StorePurchaseProperties"

	// Microsoft Learn's documented Microsoft Store subscriptions management page.
	storeManageSubscriptionsURL = "https://account.microsoft.com/services"

	// Base WinRT / COM interface IDs (Windows SDK Windows.Services.Store.idl & ShObjIdl_core.h).
	storeIIDInitializeWithWindow      = "3e68d4bd-7135-4d10-8018-9fb6d9f33fa1"
	storeIIDContextStatics            = "9c06ee5f-15c0-4e72-9330-d6191cebd19c"
	storeIIDContext                   = "ac98b6be-f4fd-4912-babd-5035e5e8bcab"
	storeIIDContext5                  = "6de6c52b-c43a-5953-b39a-71643c57d96e"
	storeIIDProductQueryResult        = "d805e6c5-d456-4ff6-8049-9076d5165f73"
	storeIIDProduct                   = "320e2c52-d760-450a-a42b-67d1e901ac90"
	storeIIDSku                       = "397e6f55-4440-4f03-863c-91f3fec83d79"
	storeIIDPrice                     = "55ba94c4-15f1-407c-8f06-006380f4df0b"
	storeIIDSubscriptionInfo          = "4189776a-0559-43ac-a9c6-3ab0011fb8eb"
	storeIIDCollectionData            = "8aa4c3b3-5bb3-441a-2ab4-4dab73d5ce67"
	storeIIDAppLicense                = "f389f9de-73c0-45ce-9bab-b2fe3e5eafd3"
	storeIIDLicense                   = "26dc9579-4c4f-4f30-bc89-649f60e36055"
	storeIIDPurchaseResult            = "add28552-f96a-463d-a7bb-c20b4fca6952"
	storeIIDConsumableResult          = "ea5dab72-6a00-4052-be5b-bfdab4433352"
	storeIIDPurchasePropertiesFactory = "a768f59e-fefd-489f-9a17-22a593e68b9d"
	storeIIDPurchaseProperties        = "836278f3-ff87-4364-a5b4-fd2153ebe43b"

	// Parameterized WinRT interface IDs derived via RFC 4122 UUIDv5 (namespace 11f47ad5-7b73-42c0-abae-878b1e16adee).
	storeIIDIterableHString        = "e2fcc7c1-3bfc-5a0b-b2b0-72e769d1cb7e"
	storeIIDIteratorHString        = "8c304ebb-6615-50a4-8829-879ecd443236"
	storeIIDIterableKVPProduct     = "78a33722-abfb-57c0-853f-5616a3ab8d57"
	storeIIDIterableKVPLicense     = "ca8ba445-6f4d-5da9-95ee-42cf118def63"
	storeIIDProductQueryCompleted  = "02f4a42c-0458-58d6-923c-b44ba8ef2222"
	storeIIDPurchaseCompleted      = "1d9f89ee-2fce-54e6-a0a9-52d00c52cc3a"
	storeIIDAppLicenseCompleted    = "ceff1e09-e506-50ad-a908-52038c256552"
	storeIIDConsumableCompleted    = "3f2bb178-3c4e-56ed-86a5-ad13797cfbfd"
	storeIIDOfflineLicensesChanged = "d5a00ac7-082d-547c-a04b-2540c1cde97a"
)

// Windows.Services.Store.StorePurchaseStatus values.
const (
	storePurchaseSucceeded        int32 = 0
	storePurchaseAlreadyPurchased int32 = 1
	storePurchaseNotPurchased     int32 = 2
	storePurchaseNetworkError     int32 = 3
	storePurchaseServerError      int32 = 4
)

// Windows.Services.Store.StoreConsumableStatus values.
const (
	storeConsumableSucceeded            int32 = 0
	storeConsumableInsufficientQuantity int32 = 1
	storeConsumableNetworkError         int32 = 2
	storeConsumableServerError          int32 = 3
)

// Windows.Services.Store.StoreDurationUnit values.
const (
	storeDurationMinute int32 = 0
	storeDurationHour   int32 = 1
	storeDurationDay    int32 = 2
	storeDurationWeek   int32 = 3
	storeDurationMonth  int32 = 4
	storeDurationYear   int32 = 5
)

// HRESULT values relevant to Windows.Services.Store calls.
const (
	storeHRNotImpl           uint32 = 0x80004001 // E_NOTIMPL
	storeHRNoInterface       uint32 = 0x80004002 // E_NOINTERFACE
	storeHRAbort             uint32 = 0x80004004 // E_ABORT
	storeHRClassNotAvailable uint32 = 0x80040111 // CLASS_E_CLASSNOTAVAILABLE
	storeHRClassNotReg       uint32 = 0x80040154 // REGDB_E_CLASSNOTREG
	storeHRNotSupported      uint32 = 0x80070032 // HRESULT_FROM_WIN32(ERROR_NOT_SUPPORTED)
	storeHRNotFound          uint32 = 0x80070490 // HRESULT_FROM_WIN32(ERROR_NOT_FOUND)
	storeHRCancelled         uint32 = 0x800704c7 // HRESULT_FROM_WIN32(ERROR_CANCELLED)
	storeHRNoPackage         uint32 = 0x80073d54 // HRESULT_FROM_WIN32(APPMODEL_ERROR_NO_PACKAGE)
	storeHRNoLicense         uint32 = 0x803f6107 // Microsoft Store: app has no Store association/license
)

// storeAddonProductKinds lists the Microsoft Store product kinds for add-ons.
// Subscriptions are "Durable" products whose SKU sets IsSubscription=true.
var storeAddonProductKinds = []string{"Durable", "Consumable", "UnmanagedConsumable"}

// storeDurableProductKinds filters queries to durable and subscription add-ons.
var storeDurableProductKinds = []string{"Durable"}

// WinRT DateTime constants: 100-nanosecond intervals since 1601-01-01 00:00:00 UTC.
const (
	winRTUnixEpochTicks     int64 = 116444736000000000
	winRTMaxNonExpiringTick int64 = 2650152384000000000 // 9999-01-01T00:00:00Z
)

// storeWinRTTime converts a WinRT Windows.Foundation.DateTime UniversalTime
// value (100ns ticks since 1601-01-01 UTC) to time.Time, returning zero for
// unset dates or Microsoft Store's year-9999 non-expiring durable sentinel.
func storeWinRTTime(universalTime int64) time.Time {
	if universalTime <= 0 || universalTime >= winRTMaxNonExpiringTick {
		return time.Time{}
	}
	unixTicks := universalTime - winRTUnixEpochTicks
	sec := unixTicks / 10_000_000
	nsec := (unixTicks % 10_000_000) * 100
	if nsec < 0 {
		sec--
		nsec += 1_000_000_000
	}
	return time.Unix(sec, nsec).UTC()
}

// storeProductIDFromSkuStoreID extracts the product StoreId from a Store
// SkuStoreId ("<ProductStoreId>/<SkuId>"), or returns skuStoreID unchanged.
func storeProductIDFromSkuStoreID(skuStoreID string) string {
	skuStoreID = strings.TrimSpace(skuStoreID)
	if prod, _, ok := strings.Cut(skuStoreID, "/"); ok && prod != "" {
		return prod
	}
	return skuStoreID
}

// storeLooksLikeStoreID reports whether s matches Microsoft Store's 12-character
// alphanumeric StoreId format (for example "9NBLGGH42CFD").
func storeLooksLikeStoreID(s string) bool {
	if len(s) != 12 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isUpper := c >= 'A' && c <= 'Z'
		isLower := c >= 'a' && c <= 'z'
		if !isDigit && !isUpper && !isLower {
			return false
		}
	}
	return true
}

// storeProductType maps Microsoft Store's ProductKind and SKU IsSubscription
// flag to driver.ProductType.
func storeProductType(productKind string, isSubscription bool) driver.ProductType {
	switch strings.ToLower(strings.TrimSpace(productKind)) {
	case "consumable", "unmanagedconsumable":
		return driver.ProductConsumable
	case "durable":
		if isSubscription {
			return driver.ProductAutoRenewable
		}
		return driver.ProductNonConsumable
	default:
		if isSubscription {
			return driver.ProductAutoRenewable
		}
		return driver.ProductNonConsumable
	}
}

// storeSubscriptionPeriod maps a Microsoft Store StoreDurationUnit and period
// count to driver.SubscriptionPeriod.
func storeSubscriptionPeriod(unit int32, value uint32) driver.SubscriptionPeriod {
	n := max(int(value), 1)
	switch unit {
	case storeDurationWeek:
		return driver.SubscriptionPeriod{Unit: driver.PeriodWeek, Value: n}
	case storeDurationMonth:
		return driver.SubscriptionPeriod{Unit: driver.PeriodMonth, Value: n}
	case storeDurationYear:
		return driver.SubscriptionPeriod{Unit: driver.PeriodYear, Value: n}
	case storeDurationDay:
		return driver.SubscriptionPeriod{Unit: driver.PeriodDay, Value: n}
	case storeDurationMinute, storeDurationHour:
		// driver.PeriodUnit represents whole days or longer.
		return driver.SubscriptionPeriod{Unit: driver.PeriodDay, Value: 1}
	default:
		return driver.SubscriptionPeriod{Unit: driver.PeriodMonth, Value: n}
	}
}

// storeNumericPrice extracts a canonical decimal amount string (such as "4.99")
// from ExtendedJsonData when present, falling back to parsing FormattedPrice.
func storeNumericPrice(formatted, extendedJSON string) string {
	if p := storePriceFromJSON(extendedJSON); p != "" {
		return p
	}
	return storeParseFormattedPrice(formatted)
}

func storePriceFromJSON(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw[0] != '{' {
		return ""
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return ""
	}
	for _, key := range []string{"Price", "price", "ListPrice", "listPrice", "MSRP"} {
		if v, ok := doc[key]; ok {
			if s := storeFormatJSONNumber(v); s != "" {
				return s
			}
		}
	}
	if skus, ok := doc["DisplaySkuAvailabilities"].([]any); ok && len(skus) > 0 {
		if skuMap, ok := skus[0].(map[string]any); ok {
			if avails, ok := skuMap["Availabilities"].([]any); ok && len(avails) > 0 {
				if availMap, ok := avails[0].(map[string]any); ok {
					if om, ok := availMap["OrderManagementData"].(map[string]any); ok {
						if pr, ok := om["Price"].(map[string]any); ok {
							for _, key := range []string{"ListPrice", "MSRP"} {
								if v, ok := pr[key]; ok {
									if s := storeFormatJSONNumber(v); s != "" {
										return s
									}
								}
							}
						}
					}
				}
			}
		}
	}
	return ""
}

func storeFormatJSONNumber(v any) string {
	switch n := v.(type) {
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	case string:
		n = strings.TrimSpace(n)
		if _, err := strconv.ParseFloat(n, 64); err == nil {
			return n
		}
	}
	return ""
}

// storeParseFormattedPrice parses a locale-formatted store price string such as
// "$4.99", "€4,99", "1 234,50 €", "1,234.56", "¥160", or "Free" into a plain
// decimal number string ("4.99", "1234.50", "160", "0").
func storeParseFormattedPrice(formatted string) string {
	s := strings.TrimSpace(formatted)
	if s == "" {
		return ""
	}
	// Collect contiguous numeric tokens (digits plus internal '.', ',', spaces).
	var buf []rune
	started := false
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			buf = append(buf, r)
			started = true
		case started && (r == '.' || r == ','):
			buf = append(buf, r)
		case started && (r == ' ' || r == '\u00a0' || r == '\u202f' || r == '\''):
			// Grouping separator between digits; keep scanning.
		case started:
			goto done
		}
	}
done:
	// Trim trailing punctuation left over from currency abbreviations (e.g. "4,99.").
	for len(buf) > 0 && (buf[len(buf)-1] == '.' || buf[len(buf)-1] == ',') {
		buf = buf[:len(buf)-1]
	}
	if len(buf) == 0 {
		if strings.EqualFold(s, "free") {
			return "0"
		}
		return ""
	}
	num := string(buf)
	lastDot := strings.LastIndexByte(num, '.')
	lastComma := strings.LastIndexByte(num, ',')
	switch {
	case lastDot >= 0 && lastComma >= 0:
		// Whichever separator appears last is the decimal mark.
		if lastDot > lastComma {
			num = strings.ReplaceAll(num, ",", "")
		} else {
			num = strings.ReplaceAll(num, ".", "")
			num = strings.ReplaceAll(num, ",", ".")
		}
	case lastComma >= 0:
		// A single comma followed by 1-2 digits (or != 3 digits) is decimal;
		// multiple commas or comma + 3 digits with non-zero prefix is grouping.
		after := len(num) - lastComma - 1
		if strings.Count(num, ",") == 1 && after != 3 {
			num = strings.ReplaceAll(num, ",", ".")
		} else {
			num = strings.ReplaceAll(num, ",", "")
		}
	case lastDot >= 0:
		// Multiple dots are always grouping separators ("1.234.567").
		if strings.Count(num, ".") > 1 {
			num = strings.ReplaceAll(num, ".", "")
		}
	}
	if _, err := strconv.ParseFloat(num, 64); err != nil {
		return ""
	}
	return num
}

// storeWillAutoRenew parses optional auto-renewal fields from Microsoft Store
// license/collection ExtendedJsonData, falling back to isActive.
func storeWillAutoRenew(isActive bool, extendedJSON string) bool {
	if !isActive {
		return false
	}
	raw := strings.TrimSpace(extendedJSON)
	if raw == "" || raw[0] != '{' {
		return true
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return true
	}
	for _, key := range []string{"autoRenew", "isAutoRenew", "AutoRenew", "IsAutoRenew"} {
		if b, ok := doc[key].(bool); ok {
			return b
		}
	}
	if state, ok := doc["recurrenceState"].(string); ok {
		switch strings.ToLower(strings.TrimSpace(state)) {
		case "canceled", "cancelled", "inactive", "expired":
			return false
		case "active":
			return true
		}
	}
	return true
}

// storeRawProduct is the pure-Go projection read from WinRT IStoreProduct and
// its primary IStoreSku / IStorePrice / IStoreSubscriptionInfo / IStoreCollectionData.
type storeRawProduct struct {
	StoreID                  string
	InAppOfferToken          string
	ProductKind              string
	Title                    string
	Description              string
	FormattedPrice           string
	FormattedBasePrice       string
	FormattedRecurrencePrice string
	CurrencyCode             string
	ExtendedJSON             string
	IsInUserCollection       bool
	IsSubscription           bool
	HasBillingPeriod         bool
	BillingPeriod            uint32
	BillingPeriodUnit        int32
	HasTrialPeriod           bool
	TrialPeriod              uint32
	TrialPeriodUnit          int32
	SkuStoreID               string
	CollectionIsTrial        bool
	CollectionAcquired       int64
	CollectionStart          int64
	CollectionEnd            int64
	CollectionExtendedJSON   string
}

// storeRawLicense is the pure-Go projection read from WinRT IStoreLicense.
type storeRawLicense struct {
	SkuStoreID      string
	InAppOfferToken string
	IsActive        bool
	ExpirationDate  int64
	ExtendedJSON    string
}

// storeBuildProduct converts a raw StoreProduct projection into driver.Product.
func storeBuildProduct(raw storeRawProduct, preferredID string) driver.Product {
	id := preferredID
	if id == "" {
		id = raw.StoreID
	}
	pt := storeProductType(raw.ProductKind, raw.IsSubscription)
	displayPrice := raw.FormattedPrice
	if displayPrice == "" && raw.IsSubscription {
		displayPrice = raw.FormattedRecurrencePrice
	}
	if displayPrice == "" {
		displayPrice = raw.FormattedBasePrice
	}
	p := driver.Product{
		ID:           id,
		Type:         pt,
		Title:        raw.Title,
		Description:  raw.Description,
		DisplayPrice: displayPrice,
		Price:        storeNumericPrice(displayPrice, raw.ExtendedJSON),
		CurrencyCode: raw.CurrencyCode,
	}
	if pt == driver.ProductAutoRenewable {
		sub := &driver.Subscription{
			GroupID: id,
		}
		if raw.HasBillingPeriod {
			sub.Period = storeSubscriptionPeriod(raw.BillingPeriodUnit, raw.BillingPeriod)
		} else {
			sub.Period = driver.SubscriptionPeriod{Unit: driver.PeriodMonth, Value: 1}
		}
		if raw.HasTrialPeriod && raw.TrialPeriod > 0 {
			sub.IntroductoryOffer = &driver.SubscriptionOffer{
				DisplayPrice: "0",
				Period:       storeSubscriptionPeriod(raw.TrialPeriodUnit, raw.TrialPeriod),
				PeriodCount:  1,
				PaymentMode:  driver.OfferFreeTrial,
			}
		}
		p.Subscription = sub
	}
	return p
}

// storeIsUnavailableHR reports whether hr means Microsoft Store services are
// unavailable in the current process (for example unpackaged Win32 exe without
// MSIX package identity, missing WinRT class, or sideloaded package without a
// Store association).
func storeIsUnavailableHR(hr uint32) bool {
	switch hr {
	case storeHRNoPackage, storeHRNoLicense, storeHRNotSupported,
		storeHRClassNotReg, storeHRClassNotAvailable, storeHRNotImpl, storeHRNoInterface:
		return true
	}
	return false
}

// storeHResultAnswer maps a failing HRESULT from Windows.Services.Store to a
// driver.PurchaseAnswer.
func storeHResultAnswer(what string, hr uint32) *driver.PurchaseAnswer {
	if hr == storeHRCancelled || hr == storeHRAbort {
		return &driver.PurchaseAnswer{Error: driver.PurchaseCancelled}
	}
	if storeIsUnavailableHR(hr) {
		return &driver.PurchaseAnswer{Error: driver.PurchasesUnavailable}
	}
	return &driver.PurchaseAnswer{
		Error:   driver.PurchaseFailed,
		Message: fmt.Sprintf("%s (0x%08x)", what, hr),
	}
}

// storePurchaseResultAnswer maps IStorePurchaseResult's Status and
// ExtendedError to a driver.PurchaseAnswer.
func storePurchaseResultAnswer(status int32, extendedHR uint32, tx *driver.Transaction) *driver.PurchaseAnswer {
	switch status {
	case storePurchaseSucceeded:
		if tx == nil {
			return &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: "missing transaction"}
		}
		return &driver.PurchaseAnswer{Transaction: tx}
	case storePurchaseAlreadyPurchased:
		msg := "already purchased"
		if extendedHR != 0 {
			msg = fmt.Sprintf("already purchased (0x%08x)", extendedHR)
		}
		return &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: msg}
	case storePurchaseNotPurchased:
		if extendedHR == 0 || extendedHR == storeHRCancelled || extendedHR == storeHRAbort {
			return &driver.PurchaseAnswer{Error: driver.PurchaseCancelled}
		}
		return storeHResultAnswer("purchase not completed", extendedHR)
	case storePurchaseNetworkError:
		msg := "network error"
		if extendedHR != 0 {
			msg = fmt.Sprintf("network error (0x%08x)", extendedHR)
		}
		return &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: msg}
	case storePurchaseServerError:
		if storeIsUnavailableHR(extendedHR) {
			return &driver.PurchaseAnswer{Error: driver.PurchasesUnavailable}
		}
		msg := "server error"
		if extendedHR != 0 {
			msg = fmt.Sprintf("server error (0x%08x)", extendedHR)
		}
		return &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: msg}
	default:
		if extendedHR != 0 {
			return storeHResultAnswer("purchase failed", extendedHR)
		}
		return &driver.PurchaseAnswer{
			Error:   driver.PurchaseFailed,
			Message: fmt.Sprintf("unknown store purchase status %d", status),
		}
	}
}

// storeConsumableResultAnswer maps IStoreConsumableResult's Status and
// ExtendedError to a driver.PurchaseAnswer and reports whether the failure is
// transient (allowing FinishTransaction to be retried).
func storeConsumableResultAnswer(status int32, extendedHR uint32) (ans *driver.PurchaseAnswer, retryable bool) {
	switch status {
	case storeConsumableSucceeded:
		return &driver.PurchaseAnswer{}, false
	case storeConsumableInsufficientQuantity:
		msg := "insufficient consumable quantity"
		if extendedHR != 0 {
			msg = fmt.Sprintf("insufficient consumable quantity (0x%08x)", extendedHR)
		}
		return &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: msg}, false
	case storeConsumableNetworkError:
		msg := "network error"
		if extendedHR != 0 {
			msg = fmt.Sprintf("network error (0x%08x)", extendedHR)
		}
		return &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: msg}, true
	case storeConsumableServerError:
		if storeIsUnavailableHR(extendedHR) {
			return &driver.PurchaseAnswer{Error: driver.PurchasesUnavailable}, false
		}
		msg := "server error"
		if extendedHR != 0 {
			msg = fmt.Sprintf("server error (0x%08x)", extendedHR)
		}
		return &driver.PurchaseAnswer{Error: driver.PurchaseFailed, Message: msg}, true
	default:
		if extendedHR != 0 {
			return storeHResultAnswer("consumable fulfillment failed", extendedHR), true
		}
		return &driver.PurchaseAnswer{
			Error:   driver.PurchaseFailed,
			Message: fmt.Sprintf("unknown consumable status %d", status),
		}, true
	}
}

// storeBuildEntitlements combines active AddOnLicenses from GetAppLicenseAsync
// with owned durable/subscription products from GetUserCollectionAsync into
// driver.Transaction entitlements (excluding consumables, per CurrentEntitlements).
func storeBuildEntitlements(licenses []storeRawLicense, collection []storeRawProduct, preferredByStoreID map[string]string) []driver.Transaction {
	collByStore := make(map[string]storeRawProduct, len(collection))
	for _, p := range collection {
		if p.StoreID != "" {
			collByStore[strings.ToUpper(p.StoreID)] = p
		}
	}

	seen := map[string]bool{}
	var out []driver.Transaction

	for _, lic := range licenses {
		if !lic.IsActive {
			continue
		}
		storeID := storeProductIDFromSkuStoreID(lic.SkuStoreID)
		if storeID == "" {
			continue
		}
		key := strings.ToUpper(storeID)
		coll, hasColl := collByStore[key]
		if hasColl && storeProductType(coll.ProductKind, coll.IsSubscription) == driver.ProductConsumable {
			continue
		}
		seen[key] = true

		productID := storePreferredProductID(storeID, lic.InAppOfferToken, coll.InAppOfferToken, preferredByStoreID)
		exp := storeWinRTTime(lic.ExpirationDate)
		isSub := (hasColl && coll.IsSubscription) || !exp.IsZero()
		pt := driver.ProductNonConsumable
		if isSub {
			pt = driver.ProductAutoRenewable
		}
		purchaseDate := storeWinRTTime(coll.CollectionAcquired)
		if purchaseDate.IsZero() {
			purchaseDate = storeWinRTTime(coll.CollectionStart)
		}
		if exp.IsZero() {
			exp = storeWinRTTime(coll.CollectionEnd)
		}
		signed := lic.ExtendedJSON
		if signed == "" {
			signed = coll.CollectionExtendedJSON
		}
		txID := lic.SkuStoreID
		if txID == "" {
			txID = storeID
		}
		tr := driver.Transaction{
			ID:             txID,
			OriginalID:     txID,
			ProductID:      productID,
			ProductType:    pt,
			PurchaseDate:   purchaseDate,
			ExpirationDate: exp,
			Quantity:       1,
			Environment:    "Production",
			Signed:         signed,
			Verified:       true,
		}
		if hasColl && coll.CollectionIsTrial {
			tr.Offer = &driver.TransactionOffer{
				Type:        driver.OfferIntroductory,
				PaymentMode: driver.OfferFreeTrial,
			}
		}
		out = append(out, tr)
	}

	for _, p := range collection {
		if !p.IsInUserCollection || p.StoreID == "" {
			continue
		}
		pt := storeProductType(p.ProductKind, p.IsSubscription)
		if pt == driver.ProductConsumable {
			continue
		}
		key := strings.ToUpper(p.StoreID)
		if seen[key] {
			continue
		}
		seen[key] = true

		productID := storePreferredProductID(p.StoreID, p.InAppOfferToken, "", preferredByStoreID)
		purchaseDate := storeWinRTTime(p.CollectionAcquired)
		if purchaseDate.IsZero() {
			purchaseDate = storeWinRTTime(p.CollectionStart)
		}
		exp := storeWinRTTime(p.CollectionEnd)
		txID := p.SkuStoreID
		if txID == "" {
			txID = p.StoreID
		}
		signed := p.CollectionExtendedJSON
		if signed == "" {
			signed = p.ExtendedJSON
		}
		tr := driver.Transaction{
			ID:             txID,
			OriginalID:     txID,
			ProductID:      productID,
			ProductType:    pt,
			PurchaseDate:   purchaseDate,
			ExpirationDate: exp,
			Quantity:       1,
			Environment:    "Production",
			Signed:         signed,
			Verified:       true,
		}
		if p.CollectionIsTrial {
			tr.Offer = &driver.TransactionOffer{
				Type:        driver.OfferIntroductory,
				PaymentMode: driver.OfferFreeTrial,
			}
		}
		out = append(out, tr)
	}

	return out
}

// storeBuildSubscriptionStatuses returns SubscriptionStatus entries matching
// groupID (by StoreId, SkuStoreId prefix, or InAppOfferToken).
func storeBuildSubscriptionStatuses(groupID string, licenses []storeRawLicense, collection []storeRawProduct, preferredByStoreID map[string]string) []driver.SubscriptionStatus {
	collByStore := make(map[string]storeRawProduct, len(collection))
	for _, p := range collection {
		if p.StoreID != "" {
			collByStore[strings.ToUpper(p.StoreID)] = p
		}
	}

	matchesGroup := func(storeID, offerToken string) bool {
		if strings.EqualFold(groupID, storeID) {
			return true
		}
		if offerToken != "" && strings.EqualFold(groupID, offerToken) {
			return true
		}
		if pref := preferredByStoreID[strings.ToUpper(storeID)]; pref != "" && strings.EqualFold(groupID, pref) {
			return true
		}
		return false
	}

	seen := map[string]bool{}
	var out []driver.SubscriptionStatus

	for _, lic := range licenses {
		storeID := storeProductIDFromSkuStoreID(lic.SkuStoreID)
		if storeID == "" {
			continue
		}
		key := strings.ToUpper(storeID)
		coll, hasColl := collByStore[key]
		if !matchesGroup(storeID, lic.InAppOfferToken) && !(hasColl && matchesGroup(storeID, coll.InAppOfferToken)) {
			continue
		}
		exp := storeWinRTTime(lic.ExpirationDate)
		if !hasColl && exp.IsZero() {
			continue
		}
		if hasColl && !coll.IsSubscription && exp.IsZero() {
			continue
		}
		seen[key] = true

		productID := storePreferredProductID(storeID, lic.InAppOfferToken, coll.InAppOfferToken, preferredByStoreID)
		purchaseDate := storeWinRTTime(coll.CollectionAcquired)
		if purchaseDate.IsZero() {
			purchaseDate = storeWinRTTime(coll.CollectionStart)
		}
		if exp.IsZero() {
			exp = storeWinRTTime(coll.CollectionEnd)
		}
		signed := lic.ExtendedJSON
		if signed == "" {
			signed = coll.CollectionExtendedJSON
		}
		txID := lic.SkuStoreID
		if txID == "" {
			txID = storeID
		}
		tr := driver.Transaction{
			ID:             txID,
			OriginalID:     txID,
			ProductID:      productID,
			ProductType:    driver.ProductAutoRenewable,
			PurchaseDate:   purchaseDate,
			ExpirationDate: exp,
			Quantity:       1,
			Environment:    "Production",
			Signed:         signed,
			Verified:       true,
		}
		if hasColl && coll.CollectionIsTrial {
			tr.Offer = &driver.TransactionOffer{
				Type:        driver.OfferIntroductory,
				PaymentMode: driver.OfferFreeTrial,
			}
		}
		state := driver.RenewalExpired
		if lic.IsActive {
			state = driver.RenewalSubscribed
		}
		out = append(out, driver.SubscriptionStatus{
			State:         state,
			WillAutoRenew: storeWillAutoRenew(lic.IsActive, signed),
			Transaction:   tr,
			Verified:      true,
		})
	}

	for _, p := range collection {
		if !p.IsSubscription || p.StoreID == "" {
			continue
		}
		key := strings.ToUpper(p.StoreID)
		if seen[key] || !matchesGroup(p.StoreID, p.InAppOfferToken) {
			continue
		}
		seen[key] = true

		productID := storePreferredProductID(p.StoreID, p.InAppOfferToken, "", preferredByStoreID)
		purchaseDate := storeWinRTTime(p.CollectionAcquired)
		if purchaseDate.IsZero() {
			purchaseDate = storeWinRTTime(p.CollectionStart)
		}
		exp := storeWinRTTime(p.CollectionEnd)
		txID := p.SkuStoreID
		if txID == "" {
			txID = p.StoreID
		}
		signed := p.CollectionExtendedJSON
		if signed == "" {
			signed = p.ExtendedJSON
		}
		tr := driver.Transaction{
			ID:             txID,
			OriginalID:     txID,
			ProductID:      productID,
			ProductType:    driver.ProductAutoRenewable,
			PurchaseDate:   purchaseDate,
			ExpirationDate: exp,
			Quantity:       1,
			Environment:    "Production",
			Signed:         signed,
			Verified:       true,
		}
		if p.CollectionIsTrial {
			tr.Offer = &driver.TransactionOffer{
				Type:        driver.OfferIntroductory,
				PaymentMode: driver.OfferFreeTrial,
			}
		}
		state := driver.RenewalExpired
		if p.IsInUserCollection {
			state = driver.RenewalSubscribed
		}
		out = append(out, driver.SubscriptionStatus{
			State:         state,
			WillAutoRenew: storeWillAutoRenew(p.IsInUserCollection, signed),
			Transaction:   tr,
			Verified:      true,
		})
	}

	return out
}

func storePreferredProductID(storeID, tokenA, tokenB string, preferred map[string]string) string {
	if pref := preferred[strings.ToUpper(storeID)]; pref != "" {
		return pref
	}
	if tokenA != "" {
		return tokenA
	}
	if tokenB != "" {
		return tokenB
	}
	return storeID
}

// storeProductMeta caches metadata discovered via Products queries so Purchase
// and FinishTransaction know the product's StoreId and ProductType.
type storeProductMeta struct {
	storeID     string
	offerToken  string
	preferredID string
	productType driver.ProductType
}

// pendingStoreTx tracks an unfinished transaction until FinishTransaction
// completes (fulfilling consumables via ReportConsumableFulfillmentAsync).
type pendingStoreTx struct {
	id          string
	storeID     string
	productID   string
	productType driver.ProductType
	quantity    uint32
	trackingID  [16]byte
	finishing   bool
}

// storeAsyncRun tracks one in-flight WinRT Store async operation so either its
// completion callback or window teardown claims and releases it exactly once.
type storeAsyncRun struct {
	owner  any
	cancel func()
}

// storePurchaseTracker coordinates unfinished transactions, cached product
// metadata, entitlement update diffing, and in-flight async operations.
type storePurchaseTracker struct {
	mu           sync.Mutex
	products     map[string]storeProductMeta // keyed by UPPER(storeID)
	byAlias      map[string]string           // keyed by LOWER(alias) -> UPPER(storeID)
	unfinished   map[string]*pendingStoreTx
	entitlements map[string]driver.Transaction // keyed by tx.ID for OfflineLicensesChanged diffing
	runs         map[*storeAsyncRun]struct{}
}

func (t *storePurchaseTracker) recordProduct(raw storeRawProduct, preferredID string) {
	if raw.StoreID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.products == nil {
		t.products = map[string]storeProductMeta{}
		t.byAlias = map[string]string{}
	}
	key := strings.ToUpper(raw.StoreID)
	pref := preferredID
	if pref == "" {
		if existing, ok := t.products[key]; ok && existing.preferredID != "" {
			pref = existing.preferredID
		} else {
			pref = raw.StoreID
		}
	}
	t.products[key] = storeProductMeta{
		storeID:     raw.StoreID,
		offerToken:  raw.InAppOfferToken,
		preferredID: pref,
		productType: storeProductType(raw.ProductKind, raw.IsSubscription),
	}
	t.byAlias[strings.ToLower(raw.StoreID)] = key
	if raw.InAppOfferToken != "" {
		t.byAlias[strings.ToLower(raw.InAppOfferToken)] = key
	}
	if pref != "" {
		t.byAlias[strings.ToLower(pref)] = key
	}
}

func (t *storePurchaseTracker) lookupProduct(id string) (storeProductMeta, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if key, ok := t.byAlias[strings.ToLower(id)]; ok {
		meta, exists := t.products[key]
		return meta, exists
	}
	meta, exists := t.products[strings.ToUpper(id)]
	return meta, exists
}

func (t *storePurchaseTracker) preferredIDMap() map[string]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.products) == 0 {
		return nil
	}
	out := make(map[string]string, len(t.products))
	for k, v := range t.products {
		if v.preferredID != "" {
			out[k] = v.preferredID
		}
	}
	return out
}

func (t *storePurchaseTracker) addUnfinished(tx pendingStoreTx) {
	t.mu.Lock()
	if t.unfinished == nil {
		t.unfinished = map[string]*pendingStoreTx{}
	}
	cp := tx
	t.unfinished[tx.id] = &cp
	t.mu.Unlock()
}

// beginFinish atomically reserves txID so concurrent FinishTransaction calls
// cannot double-fulfill a consumable.
func (t *storePurchaseTracker) beginFinish(txID string) (pendingStoreTx, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	tx, ok := t.unfinished[txID]
	if !ok || tx.finishing {
		return pendingStoreTx{}, false
	}
	tx.finishing = true
	return *tx, true
}

func (t *storePurchaseTracker) commitFinish(txID string) {
	t.mu.Lock()
	delete(t.unfinished, txID)
	t.mu.Unlock()
}

func (t *storePurchaseTracker) abortFinish(txID string) {
	t.mu.Lock()
	if tx, ok := t.unfinished[txID]; ok {
		tx.finishing = false
	}
	t.mu.Unlock()
}

// diffEntitlements compares latest entitlements against the last recorded
// snapshot and returns transactions that are newly added or changed.
func (t *storePurchaseTracker) diffEntitlements(latest []driver.Transaction) []driver.Transaction {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.entitlements == nil {
		t.entitlements = map[string]driver.Transaction{}
	}
	var changed []driver.Transaction
	next := make(map[string]driver.Transaction, len(latest))
	for _, tr := range latest {
		next[tr.ID] = tr
		prev, existed := t.entitlements[tr.ID]
		if !existed || !storeTransactionEqual(prev, tr) {
			changed = append(changed, tr)
		}
	}
	t.entitlements = next
	return changed
}

func storeTransactionEqual(a, b driver.Transaction) bool {
	if a.ID != b.ID || a.OriginalID != b.OriginalID || a.ProductID != b.ProductID ||
		a.ProductType != b.ProductType || !a.PurchaseDate.Equal(b.PurchaseDate) ||
		!a.ExpirationDate.Equal(b.ExpirationDate) || !a.RevocationDate.Equal(b.RevocationDate) ||
		a.Quantity != b.Quantity || a.AccountToken != b.AccountToken ||
		a.FamilyShared != b.FamilyShared || a.Upgraded != b.Upgraded ||
		a.Environment != b.Environment || a.Signed != b.Signed || a.Verified != b.Verified {
		return false
	}
	if (a.Offer == nil) != (b.Offer == nil) {
		return false
	}
	return a.Offer == nil || *a.Offer == *b.Offer
}

func (t *storePurchaseTracker) addRun(r *storeAsyncRun) {
	t.mu.Lock()
	if t.runs == nil {
		t.runs = map[*storeAsyncRun]struct{}{}
	}
	t.runs[r] = struct{}{}
	t.mu.Unlock()
}

func (t *storePurchaseTracker) claimRun(r *storeAsyncRun) bool {
	t.mu.Lock()
	_, ok := t.runs[r]
	delete(t.runs, r)
	t.mu.Unlock()
	return ok
}

// cancelOwner detaches all active runs owned by owner under lock and invokes
// their cancel hooks outside the lock to prevent deadlocks when WinRT's
// IAsyncInfo::Cancel synchronously invokes the completion handler.
func (t *storePurchaseTracker) cancelOwner(owner any) {
	t.mu.Lock()
	var owned []*storeAsyncRun
	for r := range t.runs {
		if r.owner == owner {
			delete(t.runs, r)
			owned = append(owned, r)
		}
	}
	t.mu.Unlock()
	for _, r := range owned {
		if r.cancel != nil {
			r.cancel()
		}
	}
}

func (t *storePurchaseTracker) activeRunCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.runs)
}

// newStoreTrackingUUID returns a random RFC 4122 UUIDv4 in both Microsoft
// mixed-endian GUID byte layout and canonical lowercase hyphenated string form.
func newStoreTrackingUUID() ([16]byte, string) {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	s := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		binary.BigEndian.Uint32(b[0:4]),
		binary.BigEndian.Uint16(b[4:6]),
		binary.BigEndian.Uint16(b[6:8]),
		binary.BigEndian.Uint16(b[8:10]),
		b[10:16],
	)
	// Convert first three fields from RFC 4122 big-endian to Windows GUID little-endian.
	var win [16]byte
	binary.LittleEndian.PutUint32(win[0:4], binary.BigEndian.Uint32(b[0:4]))
	binary.LittleEndian.PutUint16(win[4:6], binary.BigEndian.Uint16(b[4:6]))
	binary.LittleEndian.PutUint16(win[6:8], binary.BigEndian.Uint16(b[6:8]))
	copy(win[8:16], b[8:16])
	return win, s
}

// storeMatchRequestedProducts orders and filters raw StoreProducts to match
// requestedIDs (by StoreId or InAppOfferToken), leaving out unknown IDs.
func storeMatchRequestedProducts(requestedIDs []string, raw []storeRawProduct) ([]driver.Product, []storeRawProduct) {
	byStoreID := make(map[string]storeRawProduct, len(raw))
	byToken := make(map[string]storeRawProduct, len(raw))
	for _, p := range raw {
		if p.StoreID != "" {
			byStoreID[strings.ToUpper(p.StoreID)] = p
		}
		if p.InAppOfferToken != "" {
			byToken[strings.ToLower(p.InAppOfferToken)] = p
		}
	}
	var products []driver.Product
	var matched []storeRawProduct
	seen := map[string]bool{}
	for _, id := range requestedIDs {
		if id == "" {
			continue
		}
		p, ok := byStoreID[strings.ToUpper(id)]
		if !ok {
			p, ok = byToken[strings.ToLower(id)]
		}
		if !ok {
			continue
		}
		dedup := strings.ToUpper(p.StoreID)
		if dedup == "" {
			dedup = strings.ToLower(id)
		}
		if seen[dedup] {
			continue
		}
		seen[dedup] = true
		products = append(products, storeBuildProduct(p, id))
		matched = append(matched, p)
	}
	return products, matched
}

// storeUnmatchedIDs returns the IDs from requestedIDs not present in matched.
func storeUnmatchedIDs(requestedIDs []string, matched []storeRawProduct) []string {
	foundStore := make(map[string]bool, len(matched))
	foundToken := make(map[string]bool, len(matched))
	for _, p := range matched {
		if p.StoreID != "" {
			foundStore[strings.ToUpper(p.StoreID)] = true
		}
		if p.InAppOfferToken != "" {
			foundToken[strings.ToLower(p.InAppOfferToken)] = true
		}
	}
	var missing []string
	for _, id := range requestedIDs {
		if id == "" {
			continue
		}
		if !foundStore[strings.ToUpper(id)] && !foundToken[strings.ToLower(id)] && !slices.Contains(missing, id) {
			missing = append(missing, id)
		}
	}
	return missing
}
