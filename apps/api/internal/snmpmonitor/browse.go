package snmpmonitor

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/deranjer/vigara/internal/synology"
	"github.com/jackc/pgx/v5"
)

func (s *Service) browse(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authorizeAdmin(w, r); !ok {
		return
	}
	deviceID := r.PathValue("deviceID")
	if !validDeviceID(deviceID) {
		http.Error(w, "invalid device ID", http.StatusBadRequest)
		return
	}
	var input struct {
		Root  string `json:"root"`
		After string `json:"after"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid MIB browse request", http.StatusBadRequest)
		return
	}
	root, cursor, err := synology.BrowseRoots(input.Root, input.After)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	select {
	case s.browseSlots <- struct{}{}:
		defer func() { <-s.browseSlots }()
	default:
		http.Error(w, "MIB browsing is busy. Try again shortly.", http.StatusTooManyRequests)
		return
	}
	var address, version string
	var sealed []byte
	ctx := r.Context()
	err = s.pool.QueryRow(ctx, `SELECT host(address),snmp_version,credentials FROM synology_monitors WHERE device_id=$1`, deviceID).Scan(&address, &version, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "SNMP monitor not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "could not load SNMP monitor", http.StatusInternalServerError)
		return
	}
	collector, err := s.collector(deviceID, address, version, sealed)
	if err != nil {
		http.Error(w, "SNMP credentials could not be loaded. Check device settings.", http.StatusConflict)
		return
	}
	result, err := collector.Browse(ctx, root, cursor)
	if err != nil {
		http.Error(w, "The NAS did not return a valid SNMP response. Check the SNMP settings and network access.", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(result)
}
