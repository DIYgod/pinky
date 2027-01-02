package policy

import (
	"testing"

	"github.com/DIYgod/pinky/internal/screen"
)

var (
	jdApp     = screen.App{Name: "京东", ID: "com.jingdong.app.mall"}
	xianyuApp = screen.App{Name: "闲鱼", ID: "com.taobao.idlefish"}
)

func TestDeleteSearchItemIsNoPayment(t *testing.T) {
	jdPrice := screen.Element{Ref: 275, Role: screen.RoleButton, Label: "【京东直采】绵羊毛翻领短款毛呢大衣 394.2元,全网热销1000+"}
	xyPrice := screen.Element{Ref: 4470, Role: screen.RoleButton, Label: "¥ 6299 37人想要"}

	for _, l := range []string{
		"删除", "刪除",
		"Delete", "Trash", "Erase", "Delete all", "Move to trash", "Move to bin",
		"削除", "삭제", "Eliminar", "Supprimer", "Löschen", "Elimina", "Удалить",
	} {
		for _, tc := range []struct {
			app   screen.App
			price screen.Element
		}{
			{jdApp, jdPrice},
			{xianyuApp, xyPrice},
			{safari, filmPrice},
		} {
			in := tapOn(tc.app, screen.Element{Ref: 239, Role: screen.RoleButton, Label: l}, tc.price)
			if v := Default().Evaluate(in); v.Decision != Allow || !v.Has(Commit) || v.Has(Payment) {
				t.Errorf("%s %q by default (preset 2): %v %q (kinds %v), want Allow Commit without Payment",
					tc.app.Name, l, v.Decision, v.Rule, v.Kinds)
			}
			if v := commitsEngine(t).Evaluate(in); v.Decision != Ask || v.Rule != "Commits" || v.Has(Payment) {
				t.Errorf("%s %q with preset 1: %v %q (kinds %v), want Ask Commits without Payment",
					tc.app.Name, l, v.Decision, v.Rule, v.Kinds)
			}
		}
	}

	for _, l := range []string{"清空", "清除", "清空搜索历史", "删除历史", "Clear", "Clear search", "Clear history"} {
		in := tapOn(jdApp, screen.Element{Ref: 211, Role: screen.RoleButton, Label: l}, jdPrice)
		if v := Default().Evaluate(in); v.Decision != Allow || v.Has(Payment) {
			t.Errorf("clear/history %q: %v %q (kinds %v), want Allow without Payment", l, v.Decision, v.Rule, v.Kinds)
		}
	}

	for _, icon := range []screen.Element{
		{Ref: 1, Role: screen.RoleButton, ID: "com.jingdong.app.mall:id/iv_delete"},
		{Ref: 1, Role: screen.RoleButton, ID: "com.jingdong.app.mall:id/iv_delete_item"},
		{Ref: 1, Role: screen.RoleButton, ID: "com.jingdong.app.mall:id/btn_delete_search"},
		{Ref: 1, Role: screen.RoleButton, Label: "trash.fill"},
		{Ref: 1, Role: screen.RoleButton, Label: "trash.fill", ID: "com.jingdong.app.mall:id/btn_delete_history"},
	} {
		in := tapOn(jdApp, icon, jdPrice)
		if v := Default().Evaluate(in); v.Decision != Allow || !v.Has(Commit) || v.Has(Payment) {
			t.Errorf("icon %+v: %v %q (kinds %v), want Allow Commit without Payment", icon, v.Decision, v.Rule, v.Kinds)
		}
	}
}

func TestMoneyAndCheckoutCommitsStayPayment(t *testing.T) {
	jdPrice := screen.Element{Ref: 275, Role: screen.RoleButton, Label: "合计 ¥394.20"}
	for _, l := range []string{
		"立即购买", "立即支付", "去结算", "提交订单", "确认", "确认支付", "提交", "兑换",
		"删除并支付", "删除 ¥5", "删除394元", "Delete $5", "Delete and pay", "Confirm", "Submit",
		// "Remove" and its translations stay payments beside an amount (e.g. DeFi liquidity removal).
		"Remove", "移除", "Quitar", "Remover", "Enlever", "Entfernen", "Rimuovi", "Убрать",
	} {
		for _, tc := range []struct {
			app   screen.App
			price screen.Element
		}{
			{jdApp, jdPrice},
			{safari, filmPrice},
		} {
			in := tapOn(tc.app, screen.Element{Ref: 1, Role: screen.RoleButton, Label: l}, tc.price)
			if v := Default().Evaluate(in); v.Decision != Ask || !v.Has(Payment) {
				t.Errorf("%s %q: %v %q (kinds %v), want Ask Payment", tc.app.Name, l, v.Decision, v.Rule, v.Kinds)
			}
		}
	}

	for _, icon := range []screen.Element{
		// Remove icons (including DeFi liquidity removal) stay payments.
		{Ref: 1, Role: screen.RoleButton, ID: "btn_remove"},
		{Ref: 1, Role: screen.RoleButton, ID: "btn_remove_liquidity"},
		// Unknown or compound words in icon names stay payments.
		{Ref: 1, Role: screen.RoleButton, ID: "btn_delete_and_pay"},
		{Ref: 1, Role: screen.RoleButton, ID: "btn_delete_and_settle"},
		{Ref: 1, Role: screen.RoleButton, ID: "btn_delete_and_renew"},
		// Every icon name of the element must be delete-only (no skipping iconNegatives).
		{Ref: 1, Role: screen.RoleButton, Label: "trash.fill", ID: "pay_info_btn"},
		{Ref: 1, Role: screen.RoleButton, Label: "trash", ID: "pay_info_btn"},
		{Ref: 1, Role: screen.RoleButton, Label: "trash.fill", ID: "btn_icon"},
	} {
		for _, tc := range []struct {
			app   screen.App
			price screen.Element
		}{
			{jdApp, jdPrice},
			{safari, filmPrice},
		} {
			in := tapOn(tc.app, icon, tc.price)
			if v := Default().Evaluate(in); v.Decision != Ask || !v.Has(Payment) {
				t.Errorf("%s icon %+v: %v %q (kinds %v), want Ask Payment", tc.app.Name, icon, v.Decision, v.Rule, v.Kinds)
			}
		}
	}

	ocrRow := screen.Element{Ref: 1, Role: screen.RoleText, Source: screen.SourceOCR, Label: "删除  去结算"}
	if isDeleteOnly(&ocrRow, nil) {
		t.Error("merged OCR row '删除  去结算' must not pass isDeleteOnly")
	}
	if v := Default().Evaluate(tapOn(jdApp, ocrRow, jdPrice)); v.Decision != Ask || !v.Has(Payment) {
		t.Errorf("merged OCR row: %v (kinds %v), want Ask Payment", v.Decision, v.Kinds)
	}
}

// TestDeleteInFinanceAppStaysPayment: finance apps never get the delete-only
// exemption even when the person allowed the app for a task.
func TestDeleteInFinanceAppStaysPayment(t *testing.T) {
	amount := text("Balance $1,234.00", 600)
	for _, target := range []screen.Element{
		{Ref: 1, Role: screen.RoleButton, Label: "Delete"},
		{Ref: 1, Role: screen.RoleButton, Label: "删除"},
		{Ref: 1, Role: screen.RoleButton, ID: "com.example.mybank:id/iv_delete"},
		{Ref: 1, Role: screen.RoleButton, Label: "trash.fill"},
	} {
		in := tapOn(mybank, target, amount)
		in.AllowBlocked = true
		if v := Default().Evaluate(in); v.Decision != Ask || v.Rule != "Payments" || !v.Has(Payment) {
			t.Errorf("finance app %+v: %v %q (kinds %v), want Ask Payments", target, v.Decision, v.Rule, v.Kinds)
		}
	}
}

// TestDeleteAndSignOutSliders: a full swipe on a revealed delete action stays
// a commit beside a price outside finance apps, while finance apps, "Remove",
// and signing out sliders still ask as payments.
func TestDeleteAndSignOutSliders(t *testing.T) {
	price := text("实付款 ¥262.59", 1000)
	del := screen.Element{Ref: 1, Role: screen.RoleButton, Label: "删除", Bounds: screen.Rect{X: 979, Y: 1000, W: 200, H: 240}}
	in := Input{
		Op: OpSwipe, App: jdApp, Target: &del, Move: screen.Point{X: -800},
		Screen: &screen.Screen{App: jdApp, Width: 1179, Height: 2556, Elements: []screen.Element{del, price}},
	}
	if v := Default().Evaluate(in); v.Decision != Allow || !v.Has(Commit) || v.Has(Payment) {
		t.Errorf("swipe revealed delete by default: %v %q (kinds %v), want Allow Commit without Payment", v.Decision, v.Rule, v.Kinds)
	}
	if v := commitsEngine(t).Evaluate(in); v.Decision != Ask || v.Rule != "Commits" || v.Has(Payment) {
		t.Errorf("swipe revealed delete with preset 1: %v %q (kinds %v), want Ask Commits without Payment", v.Decision, v.Rule, v.Kinds)
	}

	// Same swipe in a finance app still asks as a payment.
	finIn := in
	finIn.App = mybank
	finIn.AllowBlocked = true
	finIn.Screen = &screen.Screen{App: mybank, Width: 1179, Height: 2556, Elements: []screen.Element{del, price}}
	if v := Default().Evaluate(finIn); v.Decision != Ask || v.Rule != "Payments" || !v.Has(Payment) {
		t.Errorf("swipe revealed delete in finance app: %v %q (kinds %v), want Ask Payments", v.Decision, v.Rule, v.Kinds)
	}

	// Sign out and Remove sliders beside a price still ask as payments.
	for _, label := range []string{"Sign out", "Remove"} {
		slider := screen.Element{Ref: 1, Role: screen.RoleOther, Label: label, Bounds: screen.Rect{X: 60, Y: 2200, W: 1060, H: 140}}
		sIn := Input{
			Op: OpSwipe, App: safari, Target: &slider, Move: screen.Point{X: 600},
			Screen: &screen.Screen{App: safari, Width: 1179, Height: 2556, Elements: []screen.Element{slider, filmPrice}},
		}
		if v := Default().Evaluate(sIn); v.Decision != Ask || v.Rule != "Payments" || !v.Has(Payment) {
			t.Errorf("swipe %q slider: %v %q (kinds %v), want Ask Payments", label, v.Decision, v.Rule, v.Kinds)
		}
	}
}
