// Command worker relays outbox events, runs queued jobs and the periodic scheduler (LLD 11).
package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"

	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/admin"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/checkout"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/electrons"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/issues"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/launch"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/membership"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/notify"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/payment"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/config"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/crypto"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/db"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/jobs"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/logx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/outbox"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/platform/redisx"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/programmes"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/provider/messaging"
	paymentprovider "github.com/raghavkhandelwal11/Siliconia_Backend/internal/provider/payment"
	payoutprovider "github.com/raghavkhandelwal11/Siliconia_Backend/internal/provider/payout"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/reviews"
	"github.com/raghavkhandelwal11/Siliconia_Backend/internal/store"
)

func main() {
	log := logx.New("worker")
	cfg, err := config.Load()
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Open(ctx, cfg.ServiceDatabaseURL())
	if err != nil {
		log.Error("postgres", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	redisOpt, err := jobs.RedisOpt(cfg.RedisURL)
	if err != nil {
		log.Error("redis", "err", err)
		os.Exit(1)
	}

	client := asynq.NewClient(redisOpt)
	defer client.Close()

	// Outbox relay: domain events → queue.
	relay := &outbox.Relay{Pool: pool, Publish: jobs.OutboxPublisher(client), Log: log}
	go relay.Run(ctx)

	// Periodic jobs. The asynq scheduler enqueues each job once per tick.
	scheduler := asynq.NewScheduler(redisOpt, &asynq.SchedulerOpts{Location: mustIST()})
	for _, p := range jobs.Schedule {
		if _, err := scheduler.Register(p.Spec, asynq.NewTask(p.Type, nil), asynq.Queue(p.Queue)); err != nil {
			log.Error("schedule", "type", p.Type, "err", err)
			os.Exit(1)
		}
	}
	go func() {
		if err := scheduler.Run(); err != nil {
			log.Error("scheduler", "err", err)
			stop()
		}
	}()

	// Job handlers. Modules register theirs here as they are built.
	mux := asynq.NewServeMux()
	mux.HandleFunc(jobs.TypeHeartbeat, func(context.Context, *asynq.Task) error {
		log.Debug("heartbeat")
		return nil
	})
	q := store.New(pool)
	checkouts := &checkout.Service{Pool: pool, Q: q, Log: log}
	issueSvc := &issues.Service{Pool: pool, Q: q, Log: log}

	// Notifications: every outbox event ("event:<topic>") goes through the
	// router; topics without a template are acknowledged and dropped.
	rdb, err := redisx.Open(ctx, cfg.RedisURL)
	if err != nil {
		log.Error("redis", "err", err)
		os.Exit(1)
	}
	defer rdb.Close()
	msgs, err := messaging.NewRouter(cfg.ProviderSMS, cfg.ProviderWhatsApp, cfg.ProviderEmail, cfg.SimNotifyURL,
		messaging.BrevoConfig{APIKey: cfg.BrevoAPIKey, From: cfg.EmailFrom, FromName: cfg.EmailFromName}, log)
	if err != nil {
		log.Error("messaging", "err", err)
		os.Exit(1)
	}
	notifier := &notify.Service{Pool: pool, Q: q, Messenger: msgs, PublicURL: cfg.PublicBaseURL, Log: log,
		Publish: func(ctx context.Context, account uuid.UUID, it notify.Item) error {
			return rdb.Publish(ctx, notify.Channel(account), notify.MarshalItem(it)).Err()
		}}
	if cfg.AlertEmail != "" {
		alerts, err := messaging.NewBrevo(messaging.BrevoConfig{APIKey: cfg.BrevoAPIKey, From: cfg.EmailFrom, FromName: cfg.EmailFromName})
		if err != nil { // a missing key must not stop the worker
			log.Warn("incident emails are off: ALERT_EMAIL also needs BREVO_API_KEY and EMAIL_FROM")
		} else {
			notifier.Alerts, notifier.AlertTo = alerts, cfg.AlertEmail
		}
	}
	mux.HandleFunc("event:", func(ctx context.Context, t *asynq.Task) error {
		id, _ := asynq.GetTaskID(ctx)
		return notifier.Handle(ctx, strings.TrimPrefix(t.Type(), "event:"), id, t.Payload())
	})
	mux.HandleFunc(jobs.TypeCloseIssues, func(ctx context.Context, _ *asynq.Task) error {
		n, err := issueSvc.CloseResolved(ctx)
		if n > 0 {
			log.Info("closed resolved issues", "count", n)
		}
		return err
	})
	pays := &payment.Service{Pool: pool, Q: q, Log: log,
		Provider: paymentprovider.NewSim(cfg.SimPayURL, cfg.SimPayAPIKey, []byte(cfg.SimPayWebhookSecret))}
	launches := &launch.Service{Pool: pool, Q: q, Redis: rdb, Secret: []byte("launch-pass:" + cfg.AuthSigningKey), Log: log}
	members := &membership.Service{Pool: pool, Q: q, Payments: pays, PublicURL: cfg.PublicBaseURL, Log: log}
	ledger := &electrons.Service{Pool: pool, Q: q}
	checkouts.Launches = launches
	mux.HandleFunc(jobs.TypeExpireOrders, func(ctx context.Context, _ *asynq.Task) error {
		n, err := checkouts.Sweep(ctx)
		if n > 0 {
			log.Info("expired unpaid orders", "count", n)
		}
		_, cerr := launches.Sweep(ctx)
		return errors.Join(err, cerr, members.Sweep(ctx))
	})
	mux.HandleFunc(jobs.TypeMatureElectrons, func(ctx context.Context, _ *asynq.Task) error {
		_, err := ledger.Mature(ctx)
		return err
	})
	mux.HandleFunc(jobs.TypeExpireElectrons, func(ctx context.Context, _ *asynq.Task) error {
		_, err := ledger.Expire(ctx)
		return err
	})
	mux.HandleFunc(jobs.TypeRenewMemberships, func(ctx context.Context, _ *asynq.Task) error {
		c, l, err := members.Renew(ctx)
		log.Info("membership renewals", "charged", c, "lapsed", l)
		return err
	})
	box, err := crypto.NewBox(cfg.EncryptionMasterKey, cfg.EncryptionPreviousKeys...)
	if err != nil {
		log.Error("crypto", "err", err)
		os.Exit(1)
	}
	prog := &programmes.Service{Pool: pool, Q: q, Box: box, Log: log,
		Payout: payoutprovider.NewSim(cfg.SimPayoutURL, cfg.SimPayoutAPIKey, []byte(cfg.SimPayoutSecret))}
	disc := &reviews.Service{Pool: pool, Q: q}
	mux.HandleFunc(jobs.TypeProductsOfWeek, func(ctx context.Context, _ *asynq.Task) error { return disc.ComputeWeek(ctx, time.Now()) })
	mux.HandleFunc(jobs.TypeSettlePools, func(ctx context.Context, _ *asynq.Task) error {
		prev := time.Now().In(time.FixedZone("IST", 19800)).AddDate(0, -1, 0).Format("2006-01")
		n, err := prog.Settle(ctx, prev)
		log.Info("reward pools settled", "period", prev, "creators", n)
		return err
	})
	mux.HandleFunc(jobs.TypeCashoutBatch, func(ctx context.Context, _ *asynq.Task) error {
		_, err := prog.Batch(ctx)
		return err
	})
	console := &admin.Service{Pool: pool, Q: q, Box: box, Payout: prog.Payout, Log: log}
	gateway := paymentprovider.NewSim(cfg.SimPayURL, cfg.SimPayAPIKey, []byte(cfg.SimPayWebhookSecret))
	webURL := "" // only a public site is checked, not a developer's own machine
	if strings.HasPrefix(cfg.PublicBaseURL, "https://") {
		webURL = strings.TrimRight(cfg.PublicBaseURL, "/")
	}
	monitor := &admin.Monitor{Svc: console, APIURL: cfg.SyntheticAPIURL, WebURL: webURL, Client: &http.Client{Timeout: 10 * time.Second},
		Sims: map[string]string{"sim-pay": cfg.SimPayURL, "sim-ship": cfg.SimShipURL, "sim-kyc": cfg.SimKYCURL, "sim-payout": cfg.SimPayoutURL}}
	mux.HandleFunc(jobs.TypePayoutBatch, func(ctx context.Context, _ *asynq.Task) error {
		id, err := console.CreateBatch(ctx, nil)
		if errors.Is(err, admin.ErrNothingDue) {
			return nil
		}
		log.Info("payout batch drafted", "id", id)
		return err
	})
	mux.HandleFunc(jobs.TypeVerifiedTags, func(ctx context.Context, _ *asynq.Task) error {
		n, err := console.RefreshVerifiedTags(ctx)
		log.Info("verified tags refreshed", "changed", n)
		return err
	})
	mux.HandleFunc(jobs.TypeSynthetic, func(ctx context.Context, _ *asynq.Task) error { return monitor.Run(ctx) })
	mux.HandleFunc(jobs.TypeReconcile, func(ctx context.Context, _ *asynq.Task) error {
		n, err := console.Reconcile(ctx, gateway, time.Now().In(time.FixedZone("IST", 19800)).AddDate(0, 0, -1))
		log.Info("reconciliation", "issues", n)
		return err
	})
	mux.HandleFunc(jobs.TypeRetryRefunds, func(ctx context.Context, _ *asynq.Task) error {
		n, err := pays.RetryRefunds(ctx)
		if n > 0 {
			log.Info("refunds sent on retry", "count", n)
		}
		_, serr := console.CheckRefunds(ctx)
		return errors.Join(err, serr)
	})
	mux.HandleFunc(jobs.TypeLedgerCheck, func(ctx context.Context, _ *asynq.Task) error {
		n, err := console.CheckLedger(ctx)
		log.Info("ledger invariant", "mismatches", n)
		return err
	})
	mux.HandleFunc(jobs.TypePurge, func(ctx context.Context, _ *asynq.Task) error {
		n, err := console.Purge(ctx)
		log.Info("retention purge", "deleted", n)
		return err
	})
	mux.HandleFunc(jobs.TypeDemoOverdue, func(ctx context.Context, _ *asynq.Task) error { return programmes.MarkOverdue(ctx, q) })
	mux.HandleFunc(jobs.TypeLaunchTick, func(ctx context.Context, _ *asynq.Task) error { return launches.Tick(ctx) })
	mux.HandleFunc(jobs.TypeLaunchAdmit, func(ctx context.Context, _ *asynq.Task) error { return launches.Admit(ctx) })

	srv := asynq.NewServer(redisOpt, asynq.Config{Concurrency: 10, Queues: jobs.Queues})
	go func() {
		if err := srv.Run(mux); err != nil {
			log.Error("worker server", "err", err)
			stop()
		}
	}()

	log.Info("worker started", "mode", cfg.Mode)
	<-ctx.Done()
	srv.Shutdown()
	scheduler.Shutdown()
	log.Info("worker stopped")
}
