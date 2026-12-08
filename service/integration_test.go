package service

import (
	"strings"
	"testing"

	"netfix/model"
)

// mockNotifier 是 Notifier 接口的测试替身，记录每一次 Notify 调用，
// 用于集成测试验证 OrderService 与消息模块之间的接口交互契约。
type mockNotifier struct {
	calls []notifyCall
}

// notifyCall 记录一次接口调用的入参。
type notifyCall struct {
	userID  uint
	orderNo string
	content string
}

// Notify 实现 Notifier 接口，仅记录调用不发送真实消息。
func (m *mockNotifier) Notify(userID uint, orderNo, content string) {
	m.calls = append(m.calls, notifyCall{userID: userID, orderNo: orderNo, content: content})
}

// byUser 返回指定用户收到的全部消息内容。
func (m *mockNotifier) byUser(userID uint) []string {
	var out []string
	for _, c := range m.calls {
		if c.userID == userID {
			out = append(out, c.content)
		}
	}
	return out
}

// newIntegrationService 创建集成测试环境：真实的 OrderService 注入 mock Notifier。
func newIntegrationService() (*OrderService, *mockNotifier) {
	mn := &mockNotifier{}
	return NewOrderService(mn), mn
}

// submitIntegrationOrder 在集成测试环境提交一张报修单。
func submitIntegrationOrder(t *testing.T, svc *OrderService) string {
	t.Helper()
	orderNo, err := svc.SubmitOrder(&model.RepairOrder{
		ReporterID:  1001,
		FaultType:   "宿舍网口故障",
		Location:    "T3-502",
		Description: "网口无信号",
	})
	if err != nil {
		t.Fatalf("提交报修单失败: %v", err)
	}
	return orderNo
}

// TestIntegrationClosedLoopNotify 集成场景一：完整闭环中 OrderService 与
// Notifier 接口的交互——派单/完工通知维修员，完工/评价通知报修人。
func TestIntegrationClosedLoopNotify(t *testing.T) {
	svc, mn := newIntegrationService()
	orderNo := submitIntegrationOrder(t, svc)

	svc.ReviewOrder(orderNo, true, "")
	svc.AssignOrder(orderNo, 2001)
	svc.AcceptOrder(orderNo, 2001)
	svc.FinishOrder(orderNo, &model.RepairRecord{FaultCause: "网口损坏", Solution: "更换模块"})
	svc.ConfirmOrder(orderNo, true, "")
	svc.Evaluate(orderNo, 5, "好评")

	// 接口契约：维修员收到派单、完工评价 2 条通知
	fixerMsgs := mn.byUser(2001)
	if len(fixerMsgs) != 2 {
		t.Errorf("维修员应收到 2 条通知, 实际 %d 条: %v", len(fixerMsgs), fixerMsgs)
	}
	// 接口契约：报修人收到完工确认通知 1 条（评价关闭通知发给维修员）
	reporterMsgs := mn.byUser(1001)
	if len(reporterMsgs) != 1 {
		t.Errorf("报修人应收到 1 条通知, 实际 %d 条: %v", len(reporterMsgs), reporterMsgs)
	}
	// 接口契约：每条通知都必须携带正确的工单号
	for _, c := range mn.calls {
		if c.orderNo != orderNo {
			t.Errorf("通知携带的工单号 = %s, 期望 %s", c.orderNo, orderNo)
		}
	}
	// 接口契约：通知内容非空
	for _, c := range mn.calls {
		if strings.TrimSpace(c.content) == "" {
			t.Errorf("存在内容为空的通知: %+v", c)
		}
	}
}

// TestIntegrationReworkNotify 集成场景二：确认不通过返工时，
// OrderService 必须调用 Notifier 通知维修人员返工。
func TestIntegrationReworkNotify(t *testing.T) {
	svc, mn := newIntegrationService()
	orderNo := submitIntegrationOrder(t, svc)

	svc.ReviewOrder(orderNo, true, "")
	svc.AssignOrder(orderNo, 2001)
	svc.AcceptOrder(orderNo, 2001)
	svc.FinishOrder(orderNo, &model.RepairRecord{FaultCause: "原因", Solution: "措施"})
	svc.ConfirmOrder(orderNo, false, "仍无法上网")

	fixerMsgs := mn.byUser(2001)
	if len(fixerMsgs) != 2 {
		t.Fatalf("维修员应收到派单+返工 2 条通知, 实际 %d 条", len(fixerMsgs))
	}
	if !strings.Contains(fixerMsgs[1], "返工") {
		t.Errorf("第二条通知应包含返工说明, 实际: %s", fixerMsgs[1])
	}
}

// TestIntegrationStatConsistency 集成场景三：StatService 经由 OrderService
// 读取数据，工单状态变化后统计结果必须保持一致。
func TestIntegrationStatConsistency(t *testing.T) {
	svc, _ := newIntegrationService()
	stat := NewStatService(svc)

	// 关闭一张：完整闭环
	closedNo := submitIntegrationOrder(t, svc)
	svc.ReviewOrder(closedNo, true, "")
	svc.AssignOrder(closedNo, 2001)
	svc.AcceptOrder(closedNo, 2001)
	svc.FinishOrder(closedNo, &model.RepairRecord{FaultCause: "网口损坏", Solution: "更换模块"})
	svc.ConfirmOrder(closedNo, true, "")
	svc.Evaluate(closedNo, 5, "好评")

	// 在修一张：另一位维修员接单但未完工，不计入工作量
	repairingNo, err := svc.SubmitOrder(&model.RepairOrder{
		ReporterID: 1002, FaultType: "无线AP故障", Location: "图书馆-3F", Description: "AP掉线",
	})
	if err != nil {
		t.Fatalf("提交第二张开单失败: %v", err)
	}
	svc.ReviewOrder(repairingNo, true, "")
	svc.AssignOrder(repairingNo, 2002)
	svc.AcceptOrder(repairingNo, 2002)

	// 取消一张：待审核直接取消
	cancelNo, err := svc.SubmitOrder(&model.RepairOrder{
		ReporterID: 1003, FaultType: "交换机故障", Location: "教学楼-2F", Description: "端口失效",
	})
	if err != nil {
		t.Fatalf("提交第三张开单失败: %v", err)
	}
	svc.CancelOrder(cancelNo, 1003)

	// 故障类型分布：统计全部 3 张工单（含已取消）
	types := stat.StatFaultTypes()
	if len(types) != 3 {
		t.Errorf("故障类型统计应含 3 类, 实际 %d 类: %+v", len(types), types)
	}

	// 工作量统计：仅统计已关闭工单，维修员#2002 不应出现
	load := stat.StatWorkload()
	if len(load) != 1 || load[0].Name != "维修员#2001" || load[0].Count != 1 {
		t.Errorf("工作量统计结果异常: %+v", load)
	}
}

// TestIntegrationCancelNotify 集成场景四：取消工单必须通过 Notifier 通知报修人，
// 保证取消事件在消息模块中可追踪。
func TestIntegrationCancelNotify(t *testing.T) {
	svc, mn := newIntegrationService()
	orderNo := submitIntegrationOrder(t, svc)

	if err := svc.CancelOrder(orderNo, 1001); err != nil {
		t.Fatalf("取消工单失败: %v", err)
	}

	msgs := mn.byUser(1001)
	if len(msgs) != 1 {
		t.Errorf("取消工单后报修人应收到 1 条取消通知, 实际 %d 条", len(msgs))
	}
}
