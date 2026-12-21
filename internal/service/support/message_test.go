package support

import (
	"errors"
	"strings"
	"testing"

	"modelorg-api/internal/model"
)

func TestCanSendTo(t *testing.T) {
	tests := []struct {
		name       string
		senderUID  int64
		senderDept int64
		isSuper    bool
		receiver   *model.User
		want       bool
	}{
		{name: "super 任意用户", senderUID: 1, senderDept: 10, isSuper: true, receiver: &model.User{ID: 9, DeptID: 99}, want: true},
		{name: "给自己", senderUID: 2, senderDept: 10, receiver: &model.User{ID: 2, DeptID: 10}, want: true},
		{name: "同部门", senderUID: 2, senderDept: 10, receiver: &model.User{ID: 3, DeptID: 10}, want: true},
		{name: "不同部门", senderUID: 2, senderDept: 10, receiver: &model.User{ID: 3, DeptID: 20}, want: false},
		{name: "双方部门为 0 不视为同部门", senderUID: 2, senderDept: 0, receiver: &model.User{ID: 3, DeptID: 0}, want: false},
		{name: "发送者部门为 0", senderUID: 2, senderDept: 0, receiver: &model.User{ID: 3, DeptID: 10}, want: false},
		{name: "nil 接收者", senderUID: 2, senderDept: 10, receiver: nil, want: false},
		{name: "非法接收者 ID", senderUID: 2, senderDept: 10, receiver: &model.User{ID: 0, DeptID: 10}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CanSendTo(tt.senderUID, tt.senderDept, tt.isSuper, tt.receiver); got != tt.want {
				t.Fatalf("CanSendTo() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestValidateReceiverAccess(t *testing.T) {
	receivers := []model.User{
		{ID: 3, DeptID: 10},
		{ID: 4, DeptID: 10},
	}
	if err := ValidateReceiverAccess(2, 10, false, receivers); err != nil {
		t.Fatalf("同部门批量发送应允许，got %v", err)
	}
	receivers = append(receivers, model.User{ID: 5, DeptID: 20})
	if err := ValidateReceiverAccess(2, 10, false, receivers); !errors.Is(err, ErrForbidden) {
		t.Fatalf("含跨部门接收者应返回 ErrForbidden，got %v", err)
	}
	if err := ValidateReceiverAccess(2, 10, true, receivers); err != nil {
		t.Fatalf("超管批量发送应允许，got %v", err)
	}
}

func TestNormalizeSendInput(t *testing.T) {
	got, ids, err := normalizeSendInput(SendMessageInput{
		Title:        "  标题  ",
		Content:      "内容",
		ReceiverUIDs: []int64{5, 0, -1, 3, 5},
		BizType:      " task ",
		BizID:        12,
	})
	if err != nil {
		t.Fatalf("normalizeSendInput error = %v", err)
	}
	if got.Title != "标题" || got.Type != model.MessageTypeSystem || got.BizType != "task" {
		t.Fatalf("normalizeSendInput = %#v", got)
	}
	if len(ids) != 2 || ids[0] != 5 || ids[1] != 3 {
		t.Fatalf("receiver ids = %v, want [5 3]", ids)
	}

	cases := []struct {
		name string
		in   SendMessageInput
		want error
	}{
		{name: "空标题", in: SendMessageInput{Title: " ", Content: "x", ReceiverUIDs: []int64{1}}, want: ErrMessageTitleRequired},
		{name: "空内容", in: SendMessageInput{Title: "t", Content: " ", ReceiverUIDs: []int64{1}}, want: ErrMessageContentRequired},
		{name: "非法类型", in: SendMessageInput{Title: "t", Content: "x", Type: "email", ReceiverUIDs: []int64{1}}, want: ErrMessageTypeInvalid},
		{name: "空接收人", in: SendMessageInput{Title: "t", Content: "x", ReceiverUIDs: []int64{0, -2}}, want: ErrMessageReceiverInvalid},
		{name: "标题过长", in: SendMessageInput{Title: strings.Repeat("a", 256), Content: "x", ReceiverUIDs: []int64{1}}, want: ErrMessageTitleTooLong},
		{name: "业务类型过长", in: SendMessageInput{Title: "t", Content: "x", BizType: strings.Repeat("b", 65), ReceiverUIDs: []int64{1}}, want: ErrMessageBizTypeTooLong},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := normalizeSendInput(tt.in); !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}
}
