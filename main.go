package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path"
	"runtime"
	"strconv"
	"time"

	_ "github.com/go-sql-driver/mysql"
	log "github.com/sirupsen/logrus"
)

// reconcileEvery is the number of 1 s loops between two ipaddresses reconciliations.
const reconcileEvery = 15

const queryTimeout = 10 * time.Second

func main() {
	initlog()

	skipState := flag.Bool("skip-state", false, "Skip state")
	onlyOnce := flag.Bool("once", false, "run once")
	shVer := flag.Bool("version", false, "show version")
	flag.Parse()

	if *shVer {
		fmt.Println(BuildVersion())
		return
	}

	config := new(Config)
	config.Load("config.yml")
	// fmt.Println(serverconfig)

	nsu := NSUpdater{}
	nsu.Init(*config)

	state := NewState("state.json")

	if *skipState {
		state.MaxId = 0
		state.Addresses = nil
	}

	ipamdb := IpamDB{}
	ipamdb.Open(config.DSN)
	defer ipamdb.Close()

	reconcile := func() {
		ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
		cur, err := ipamdb.LoadSnapshot(ctx)
		cancel()
		if err != nil {
			log.Errorf("reconcile: %v", err)
			return
		}
		plan, err := Diff(state.Addresses, cur)
		if err != nil {
			log.Errorf("reconcile: %v", err)
			return
		}
		state.SetAddresses(plan.Apply(&nsu, cur))
	}

	for loop := 0; ; loop++ {
		if loop%reconcileEvery == 0 {
			reconcile()
		}
		ipamdb.ProcessChangelogRecords(state.MaxId, func(record ChangelogRecord) bool {
			log.Infof(
				"changeid=%v  action=%v  object[type=%v id=%v] => hostname:%v  ip:%v\n",
				record.cid,
				record.caction,
				record.ctype,
				record.coid,
				record.hostname,
				record.ip,
			)

			if record.caction == "delete" {
				_ = nsu.Delete(record.hostname, record.ip) // logged inside; reconcile retries
			}

			if record.oldHostname != "" && record.oldHostname != record.hostname {
				_ = nsu.Delete(record.oldHostname, record.ip) // logged inside
			}

			if (record.caction == "add" || record.caction == "edit") && record.hostname != "" {
				_ = nsu.Ensure(record.hostname, record.ip) // logged inside; reconcile retries
			}

			return true
		})
		state.SetMaxId(ipamdb.maxlogid).Save()
		if *onlyOnce {
			break
		}
		time.Sleep(1 * time.Second)
	}
}

func initlog() {
	log.SetFormatter(&log.JSONFormatter{})
	log.SetFormatter(&log.TextFormatter{
		FullTimestamp: true,
		CallerPrettyfier: func(frame *runtime.Frame) (function string, file string) {
			fileName := path.Base(frame.File) + ":" + strconv.Itoa(frame.Line)
			//return frame.Function, fileName
			return "", fileName
		},
	})
	log.SetReportCaller(true)

	lvl, ok := os.LookupEnv("LOG_LEVEL")
	if !ok || lvl == "" {
		lvl = "info"
	}
	ll, err := log.ParseLevel(lvl)
	if err != nil {
		ll = log.DebugLevel
	}
	log.SetLevel(ll)
}
