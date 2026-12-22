package checkout_test

import (
	"context"
	"testing"
	"time"

	shipprovider "github.com/raghavkhandelwal11/Siliconia_Backend/internal/provider/shipping"
)

// slowBooking answers late, so the courier's first scans arrive before the
// shop has saved the shipment.
type slowBooking struct{ shipprovider.Provider }

func (p slowBooking) CreateShipment(ctx context.Context, r shipprovider.ShipmentRequest) (shipprovider.Shipment, error) {
	sh, err := p.Provider.CreateShipment(ctx, r)
	time.Sleep(150 * time.Millisecond)
	return sh, err
}

func TestTrackingThatArrivesBeforeTheBookingIsSavedIsNotLost(t *testing.T) {
	e := setup(t)
	bank, _, seller := e.listed("Volt Store", "Volt Cell", 279900, 5)
	e.pickup(seller)
	b, addr := e.buyer("9876511119")
	e.ship.Provider = slowBooking{e.ship.Provider}
	e.delivered(b, addr, bank, seller, "COD", "key-early-scan1") // fails unless DELIVERED
}
