// chaosapp is a small workload designed to run in Kubernetes and cause real
// failures that Healios can detect and heal. Configure via environment vars:
//
//	CHAOS_MODE        = oom | crashloop | cpu | readiness-fail | config-bad | healthy (default: healthy)
//	CHAOS_DELAY_SEC   = seconds before chaos starts       (default: 30)
//	CHAOS_MEM_MIB     = memory to allocate in OOM mode    (default: 512)
//	CHAOS_CPU_THREADS = goroutines for CPU burn            (default: 4)
//	PORT              = healthcheck port                   (default: 8080)
package main

import (
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"sync"
	"time"
)

// runHealthyLogs emits periodic application-like log messages so the pod
// appears as a real workload in the dashboard.
func runHealthyLogs() {
	messages := []string{
		"processing request batch successfully",
		"cache hit ratio: 98.5%",
		"heartbeat OK — all upstreams reachable",
		"scheduled job completed in 12ms",
		"metrics pushed to collector",
		"health check passed",
		"database connection pool: 4/10 active",
		"rate limiter: 0 requests throttled",
		"background sync finished",
		"request latency p99=18ms p50=4ms",
	}
	for {
		time.Sleep(time.Duration(3+rand.Intn(5)) * time.Second)
		log.Printf("[healthy] %s", messages[rand.Intn(len(messages))])
	}
}

func main() {
	mode := envOr("CHAOS_MODE", "healthy")
	delaySec := envInt("CHAOS_DELAY_SEC", 30)
	port := envOr("PORT", "8080")

	log.Printf("chaosapp starting: mode=%s delay=%ds port=%s", mode, delaySec, port)

	// Health/readiness endpoint — always starts healthy, toggles after chaos
	var (
		healthy   = true
		healthMu  sync.RWMutex
		startTime = time.Now()
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		healthMu.RLock()
		h := healthy
		healthMu.RUnlock()
		if !h {
			http.Error(w, "unhealthy", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintf(w, "ok — mode=%s uptime=%s", mode, time.Since(startTime).Truncate(time.Second))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "chaosapp: mode=%s uptime=%s", mode, time.Since(startTime).Truncate(time.Second))
	})
	go func() {
		if err := http.ListenAndServe(":"+port, mux); err != nil {
			log.Fatalf("http server: %v", err)
		}
	}()

	// Wait before triggering chaos
	log.Printf("waiting %ds before triggering chaos...", delaySec)
	time.Sleep(time.Duration(delaySec) * time.Second)

	switch mode {
	case "oom":
		runOOM()
	case "crashloop":
		runCrashLoop()
	case "cpu":
		runCPUBurn()
	case "readiness-fail":
		healthMu.Lock()
		healthy = false
		healthMu.Unlock()
		log.Println("readiness probe will now fail — waiting for Healios to detect")
		select {} // block forever
	case "config-bad":
		log.Fatal("[config-bad] invalid configuration injected — refusing to start")
	case "healthy":
		log.Println("running in healthy mode — emitting healthy logs")
		runHealthyLogs()
	default:
		log.Fatalf("unknown CHAOS_MODE: %s", mode)
	}
}

// runOOM allocates memory until the container is OOMKilled by the kernel.
// If we survive allocation (meaning the memory limit has already been raised
// by Healios), we release the memory and switch to healthy log mode so the
// pod stays stable after the heal.
func runOOM() {
	targetMiB := envInt("CHAOS_MEM_MIB", 512)
	log.Printf("[oom] allocating ~%d MiB to trigger OOMKill...", targetMiB)

	// Allocate in 1MiB chunks so the kernel OOM killer catches us
	var chunks [][]byte
	for i := 0; i < targetMiB; i++ {
		chunk := make([]byte, 1<<20) // 1 MiB
		// Touch pages so they're actually committed
		for j := range chunk {
			chunk[j] = byte(i + j)
		}
		chunks = append(chunks, chunk)
		if i%50 == 0 {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			log.Printf("[oom] allocated %d MiB (heap: %d MiB)", i+1, m.HeapAlloc/(1<<20))
		}
	}

	// If we reach here the limit has been raised above our target (Healios healed us).
	// Release memory, log success, and run as a healthy workload so the pod stabilises.
	log.Printf("[oom] survived allocation of %d MiB — Healios raised the limit. Switching to healthy mode.", targetMiB)
	chunks = nil
	runtime.GC()
	runHealthyLogs()
}

// runCrashLoop exits with error after a short random delay, causing K8s
// to restart the container and eventually enter CrashLoopBackOff.
func runCrashLoop() {
	delay := 2 + rand.Intn(5) // 2-6 seconds
	log.Printf("[crashloop] will crash in %ds", delay)
	time.Sleep(time.Duration(delay) * time.Second)
	log.Fatal("[crashloop] intentional crash — bye!")
}

// runCPUBurn spins hot goroutines to max out CPU and trigger throttling.
func runCPUBurn() {
	threads := envInt("CHAOS_CPU_THREADS", 4)
	log.Printf("[cpu] burning %d threads...", threads)
	for i := 0; i < threads; i++ {
		go func() {
			x := 0.0
			for {
				x += 1.1
				x *= 0.9999
			}
		}()
	}
	select {} // block forever
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	s := os.Getenv(key)
	if s == "" {
		return fallback
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return v
}
