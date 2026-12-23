package shipping

// What other modules may ask of shipping.

import (
	"context"
	"time"

	"github.com/google/uuid"

	prov "github.com/raghavkhandelwal11/Siliconia_Backend/internal/provider/shipping"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

// Parcel is a sub-order's forward shipment with its courier scans.
type Parcel struct {
	SubOrderID           uuid.UUID
	AWB, Courier, Status string
	ETA                  *time.Time
	Scans                []store.ListOrderTrackingRow
}

// ParcelsOf returns an order's forward shipments, oldest first.
func ParcelsOf(ctx context.Context, q *store.Queries, order uuid.UUID) ([]Parcel, error) {
	shipments, err := q.ListOrderShipments(ctx, order)
	if err != nil {
		return nil, err
	}
	scans, err := q.ListOrderTracking(ctx, order)
	if err != nil {
		return nil, err
	}
	var out []Parcel
	for _, sh := range shipments {
		if sh.SubOrderID == nil || sh.Kind != prov.Forward || sh.Status == "CANCELLED" {
			continue
		}
		p := Parcel{SubOrderID: *sh.SubOrderID, AWB: sh.Awb, Courier: sh.Provider, Status: sh.Status, ETA: sh.Eta}
		for _, t := range scans {
			if t.ShipmentID == sh.ID {
				p.Scans = append(p.Scans, t)
			}
		}
		out = append(out, p)
	}
	return out, nil
}

// Tracking returns the tracking number and status of a sub-order's forward
// shipment, or empty strings before it ships.
func Tracking(ctx context.Context, q *store.Queries, subOrder uuid.UUID) (awb, status string) {
	sh, err := q.GetForwardShipment(ctx, &subOrder)
	if err != nil {
		return "", ""
	}
	return sh.Awb, sh.Status
}

// SaveReturn records a booked return pickup and returns the shipment's ID.
func SaveReturn(ctx context.Context, q *store.Queries, subOrder uuid.UUID, ref, courier string, b prov.Shipment) (uuid.UUID, error) {
	id, _ := uuid.NewV7()
	_, err := q.CreateShipment(ctx, store.CreateShipmentParams{ID: id, SubOrderID: &subOrder, Kind: prov.Return, Ref: ref,
		Provider: courier, Awb: b.AWB, Status: b.Status, Eta: eta(b)})
	return id, err
}

// SaveDemo records a demo unit sent to a creator and returns the shipment's ID.
func SaveDemo(ctx context.Context, q *store.Queries, demo uuid.UUID, courier string, b prov.Shipment) (uuid.UUID, error) {
	id, _ := uuid.NewV7()
	_, err := q.CreateDemoShipment(ctx, store.CreateDemoShipmentParams{ID: id, DemoRequestID: &demo, Ref: "DEMO-" + demo.String(),
		Provider: courier, Awb: b.AWB, Status: b.Status, Eta: eta(b)})
	return id, err
}

func eta(b prov.Shipment) *time.Time {
	if b.ETA.IsZero() {
		return nil
	}
	return &b.ETA
}
