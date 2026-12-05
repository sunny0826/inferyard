package core

import "testing"

func TestProcessPortReservationPreventsCrossServiceCollision(t *testing.T) {
	svcA := &Service{reservedPorts: map[int]bool{}, services: map[string]*engineEntry{}}
	svcB := &Service{reservedPorts: map[int]bool{}, services: map[string]*engineEntry{}}

	portA, apiErr := svcA.reserveStandalonePort("127.0.0.1", 0)
	if apiErr != nil || portA <= 0 {
		t.Fatalf("svcA reserveStandalonePort failed: port=%d err=%+v", portA, apiErr)
	}
	defer svcA.releaseReservedPort(portA)

	portB, apiErr := svcB.reserveStandalonePort("127.0.0.1", 0)
	if apiErr != nil || portB <= 0 {
		t.Fatalf("svcB reserveStandalonePort failed: port=%d err=%+v", portB, apiErr)
	}
	defer svcB.releaseReservedPort(portB)

	if portA == portB {
		t.Fatalf("expected distinct reserved ports across concurrent services, both got %d", portA)
	}
	if chosen, err := ChooseFreePortExcluding("127.0.0.1", portA, nil); err != nil {
		t.Fatalf("ChooseFreePortExcluding: %v", err)
	} else if chosen == portA || chosen == portB {
		t.Fatalf("ChooseFreePortExcluding returned process-reserved port %d (held: %d, %d)", chosen, portA, portB)
	}

	svcA.releaseReservedPort(portA)
	if !svcB.tryReservePort("127.0.0.1", portA) {
		t.Fatalf("expected port %d to become reservable again after release", portA)
	}
	svcB.releaseReservedPort(portA)
}
