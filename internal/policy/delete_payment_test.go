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
		"删除", "刪除", "移除",
		"Delete", "Remove", "Trash", "Erase", "Delete all", "Move to trash", "Move to bin",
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
		{Ref: 1, Role: screen.RoleButton, Label: "trash.fill"},
		{Ref: 1, Role: screen.RoleButton, ID: "btn_remove"},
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
	} {
		in := tapOn(jdApp, screen.Element{Ref: 1, Role: screen.RoleButton, Label: l}, jdPrice)
		if v := Default().Evaluate(in); v.Decision != Ask || !v.Has(Payment) {
			t.Errorf("checkout/money button %q: %v %q (kinds %v), want Ask Payment", l, v.Decision, v.Rule, v.Kinds)
		}
	}

	compoundIcon := screen.Element{Ref: 1, Role: screen.RoleButton, ID: "btn_delete_and_pay"}
	if v := Default().Evaluate(tapOn(jdApp, compoundIcon, jdPrice)); v.Decision != Ask || !v.Has(Payment) {
		t.Errorf("compound icon: %v (kinds %v), want Ask Payment", v.Decision, v.Kinds)
	}

	ocrRow := screen.Element{Ref: 1, Role: screen.RoleText, Source: screen.SourceOCR, Label: "删除  去结算"}
	if isDeleteOnly(&ocrRow) {
		t.Error("merged OCR row '删除  去结算' must not pass isDeleteOnly")
	}
	if v := Default().Evaluate(tapOn(jdApp, ocrRow, jdPrice)); v.Decision != Ask || !v.Has(Payment) {
		t.Errorf("merged OCR row: %v (kinds %v), want Ask Payment", v.Decision, v.Kinds)
	}
}
