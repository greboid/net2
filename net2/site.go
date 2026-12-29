package net2

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-co-op/gocron/v2"
	"github.com/greboid/net2/config"
	"github.com/samber/lo"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	JsonContentType = "application/json"

	// areaIDOffset is added to area IDs so that areas can be listed alongside
	// access levels.  Net2 itself uses the plain area ID, notably in
	// individual permissions.
	areaIDOffset = 10000
)

//go:embed photoneeded.png
var photoneeded []byte

//go:embed blank.gif
var blank []byte

func (s *Site) Start() error {
	s.stateLock.Lock()
	s.Users = make(map[int]*User, 0)
	s.Departments = make(map[int]*Department)
	s.AccessLevels = make(map[int]*AccessLevel)
	s.Doors = make(map[uint64]*Door)
	s.stateLock.Unlock()
	localIDField, err := s.getLocalFieldName()
	if err != nil {
		return fmt.Errorf("unable to resolve local ID field %q: %w", s.localIDFieldName, err)
	}
	s.LocalIDField = localIDField
	s.UpdateAll()
	if s.cron == nil {
		cron, err := gocron.NewScheduler(gocron.WithLocation(time.Now().Location()))
		if err != nil {
			return err
		}
		s.cron = cron
	}
	_, err = s.cron.NewJob(
		gocron.DurationJob(time.Minute),
		gocron.NewTask(func() {
			s.UpdateAll()
		}),
		gocron.WithTags("siteupdate"),
	)
	if err != nil {
		return err
	}
	s.cron.Start()
	return nil
}

func (s *Site) Stop() {
	if s.cron == nil {
		return
	}
	err := s.cron.Shutdown()
	if err != nil {
		slog.Error("Error shutting down scheduler", "error", err, "Site", s.Name)
	}
}

// GetUnknownTokens returns any unknown token events recorded for the site;
// an empty (non-nil) slice when there are none so JSON renders as [].
func (s *Site) GetUnknownTokens() []Event {
	s.stateLock.RLock()
	defer s.stateLock.RUnlock()
	if s.UnknownTokens == nil {
		return []Event{}
	}
	return s.UnknownTokens
}

func (s *Site) GetUser(userID int) *User {
	s.stateLock.RLock()
	defer s.stateLock.RUnlock()
	return s.Users[userID]
}

func (s *Site) GetUsers() map[int]*User {
	s.stateLock.RLock()
	defer s.stateLock.RUnlock()
	return s.Users
}

func (s *Site) GetUserPicture(userID int) ([]byte, error) {
	resp, err := s.doGet(fmt.Sprintf("%s/api/v1/users/%d/image", s.BaseURL, userID))
	if err != nil {
		return nil, err
	}
	defer drainBody(resp)
	if resp.StatusCode == http.StatusNotFound {
		return photoneeded, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("user not found")
	}
	body, err := io.ReadAll(resp.Body)
	return body, nil
}

func (s *Site) GetUserPictureByLocalID(localID int) ([]byte, error) {
	var localIDString = strconv.Itoa(localID)
	s.stateLock.RLock()
	var userIDs = lo.Values(lo.PickBy(s.Users, func(_ int, user *User) bool {
		return user.LocalID == localIDString
	}))
	s.stateLock.RUnlock()
	if len(userIDs) != 1 {
		return nil, errors.New("user not found")
	}
	resp, err := s.doGet(fmt.Sprintf("%s/api/v1/users/%d/image", s.BaseURL, userIDs[0].ID))
	if err != nil {
		return nil, err
	}
	defer drainBody(resp)
	if resp.StatusCode == http.StatusNotFound {
		return photoneeded, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("user not found")
	}
	body, err := io.ReadAll(resp.Body)
	return body, nil
}

func (s *Site) GetBlankPicture() ([]byte, error) {
	return blank, nil
}

func (s *Site) GetUsersInDepartment(departmentMatch func(test Department) bool, userMatch func(test *User) bool) map[int]*User {
	s.stateLock.RLock()
	defer s.stateLock.RUnlock()
	return lo.PickBy(s.Users, func(_ int, user *User) bool {
		return lo.CountBy(user.Departments, func(department Department) bool {
			return departmentMatch(department)
		}) > 0 && userMatch(user)
	})
}

func (s *Site) GetActiveUsersInDepartment(match func(test Department) bool) map[int]*User {
	today := time.Now()
	midnight := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.Local)
	return s.GetUsersInDepartment(match, func(test *User) bool {
		return test.Expiry.After(midnight) || test.Expiry.Equal(midnight) || test.Expiry == time.Time{}
	})
}

func (s *Site) GetTodaysActiveUsersInDepartment(match func(test Department) bool) map[int]*User {
	today := time.Now()
	midnight := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.Local)
	return s.GetUsersInDepartment(match, func(test *User) bool { return test.LastUpdated.After(midnight) })
}

func (s *Site) GetCancelledUsers() any {
	return s.GetUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.CancelledDeptPrefix) }, func(test *User) bool { return true })
}

func (s *Site) GetActiveStaffToday() map[int]*User {
	return s.GetTodaysActiveUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.StaffDeptPrefix) })
}

func (s *Site) GetActiveStaff() map[int]*User {
	return s.GetActiveUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.StaffDeptPrefix) })
}

func (s *Site) GetStaff() map[int]*User {
	return s.GetUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.StaffDeptPrefix) }, func(test *User) bool { return true })
}

func (s *Site) GetActiveVisitorsToday() map[int]*User {
	return s.GetTodaysActiveUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.VisitorDeptPrefix) })
}

func (s *Site) GetActiveVisitors() map[int]*User {
	return s.GetActiveUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.VisitorDeptPrefix) })
}

func (s *Site) GetVisitors() map[int]*User {
	return s.GetUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.VisitorDeptPrefix) }, func(test *User) bool { return true })
}

func (s *Site) GetActiveContractorsToday() map[int]*User {
	return s.GetTodaysActiveUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.ContractorDeptPrefix) })
}

func (s *Site) GetActiveContractors() map[int]*User {
	return s.GetActiveUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.ContractorDeptPrefix) })
}

func (s *Site) GetContractors() map[int]*User {
	return s.GetUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.ContractorDeptPrefix) }, func(test *User) bool { return true })
}

func (s *Site) GetActiveCleanersToday() map[int]*User {
	return s.GetTodaysActiveUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.CleanerDeptPrefix) })
}

func (s *Site) GetActiveCleaners() map[int]*User {
	return s.GetActiveUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.CleanerDeptPrefix) })
}

func (s *Site) GetCleaners() map[int]*User {
	return s.GetUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.CleanerDeptPrefix) }, func(test *User) bool { return true })
}

func (s *Site) GetActiveCustomersToday() map[int]*User {
	return s.GetTodaysActiveUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.CustomerDeptPrefix) })
}

func (s *Site) GetActiveCustomers() map[int]*User {
	return s.GetActiveUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.CustomerDeptPrefix) })
}

func (s *Site) GetCustomers() map[int]*User {
	return s.GetUsersInDepartment(func(test Department) bool { return strings.HasPrefix(test.Name, s.config.CustomerDeptPrefix) }, func(test *User) bool { return true })
}

func (s *Site) GetActiveUsersToday() map[int]*User {
	return s.GetTodaysActiveUsersInDepartment(func(test Department) bool { return true })
}

func (s *Site) GetActiveUsers() map[int]*User {
	return s.GetActiveUsersInDepartment(func(test Department) bool { return true })
}

func (s *Site) GetActiveNonStaff() map[int]*User {
	return s.GetActiveUsersInDepartment(func(test Department) bool {
		return !strings.HasPrefix(test.Name, s.config.StaffDeptPrefix)
	})
}

func (s *Site) GetDoors() map[uint64]*Door {
	s.stateLock.RLock()
	defer s.stateLock.RUnlock()
	return s.Doors
}

func (s *Site) GetMonitoredDoors() map[uint64]*Door {
	s.stateLock.RLock()
	doors := lo.PickBy(s.Doors, func(_ uint64, door *Door) bool {
		return lo.CountBy(s.config.MonitoredDoors, func(monitoredDoor config.MonitoredDoor) bool {
			return uint64(monitoredDoor.ID) == door.ID
		}) > 0
	})
	s.stateLock.RUnlock()
	lo.ForEach(s.config.MonitoredDoors, func(item config.MonitoredDoor, index int) {
		if val, ok := doors[uint64(item.ID)]; ok {
			monitoredDoor := *val
			monitoredDoor.Name = item.Name
			doors[uint64(item.ID)] = &monitoredDoor
		}
	})
	return doors
}

func (s *Site) GetOpenableDoors() map[string][]config.DoorSequence {
	return lo.SliceToMap(s.config.OpenableDoors, func(item config.OpenableDoor) (string, []config.DoorSequence) {
		return item.Name, item.Sequence
	})
}

func (s *Site) GetDoor(doorID uint64) *Door {
	s.stateLock.RLock()
	defer s.stateLock.RUnlock()
	return s.Doors[doorID]
}

func (s *Site) OpenDoor(doorID uint64) error {
	jsonBytes, _ := json.Marshal(map[string]uint64{"doorId": doorID})
	if !s.hasDoor(doorID) {
		return errors.New("invalid door")
	}
	resp, err := s.doPost(fmt.Sprintf("%s/api/v1/commands/door/open", s.BaseURL), bytes.NewReader(jsonBytes))
	if err != nil {
		return err
	}
	defer drainBody(resp)
	if resp.StatusCode != 200 {
		slog.Error("Unable to open door", "Status", resp.StatusCode)
		return errors.New("unable to open door")
	}
	return nil
}

func (s *Site) OpenDoorWithRelay(doorID uint64, secondRelay bool, openTime time.Duration) error {
	var relay string
	if secondRelay {
		relay = "Relay2"
	} else {
		relay = "Relay1"
	}
	jsonBytes, _ := json.Marshal(map[string]any{
		"doorId": doorID,
		"RelayFunction": map[string]any{
			"RelayId":       relay,
			"RelayAction":   "TimedOpen",
			"RelayOpenTime": openTime.Milliseconds(),
		},
	})
	if !s.hasDoor(doorID) {
		return errors.New("invalid door")
	}
	resp, err := s.doPost(fmt.Sprintf("%s/api/v1/commands/door/control", s.BaseURL), bytes.NewReader(jsonBytes))
	if err != nil {
		return err
	}
	defer drainBody(resp)
	if resp.StatusCode != 200 {
		slog.Error("Unable to open door", "Status", resp.StatusCode)
		return errors.New("unable to open door")
	}
	return nil
}

func (s *Site) CloseDoor(doorID uint64) error {
	jsonBytes, _ := json.Marshal(map[string]uint64{"doorId": doorID})
	if !s.hasDoor(doorID) {
		return errors.New("invalid door")
	}
	resp, err := s.doPost(fmt.Sprintf("%s/api/v1/commands/door/close", s.BaseURL), bytes.NewReader(jsonBytes))
	if err != nil {
		return err
	}
	defer drainBody(resp)
	if resp.StatusCode != 200 {
		slog.Error("Unable to close door", "Status", resp.StatusCode)
		return errors.New("unable to close door")
	}
	return nil
}

func (s *Site) GetAccessLevels() map[int]*AccessLevel {
	s.stateLock.RLock()
	defer s.stateLock.RUnlock()
	return s.AccessLevels
}

func (s *Site) GetDepartments() map[int]*Department {
	s.stateLock.RLock()
	defer s.stateLock.RUnlock()
	return s.Departments
}

// UpToDate reports whether the last successful full update was within the
// last 3 minutes.
func (s *Site) UpToDate() bool {
	s.stateLock.RLock()
	defer s.stateLock.RUnlock()
	return !s.LastPolled.Before(time.Now().Add(-3 * time.Minute))
}

// hasDoor reports whether the given door is known to the site.
func (s *Site) hasDoor(doorID uint64) bool {
	s.stateLock.RLock()
	defer s.stateLock.RUnlock()
	_, ok := s.Doors[doorID]
	return ok
}

// getClient returns the current HTTP client; it is safe for concurrent use
// because the client can be replaced on authentication failures.
func (s *Site) getClient() *http.Client {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	return s.httpClient
}

// drainBody discards and closes a response body so the underlying
// connection can be reused (and is not leaked on early returns).
func drainBody(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

func (s *Site) doRequest(method string, url string, body io.Reader) (*http.Response, error) {
	// Buffer the body up front so it can be replayed if the request has to
	// be retried after re-authenticating; a consumed reader would otherwise
	// send an empty body on the retry.
	var bodyBytes []byte
	var err error
	if body != nil {
		bodyBytes, err = io.ReadAll(body)
		if err != nil {
			return nil, err
		}
	}
	var req *http.Request
	var resp *http.Response
	for tryReauth := 2; tryReauth > 0; tryReauth-- {
		if bodyBytes != nil {
			req, err = http.NewRequest(method, url, bytes.NewReader(bodyBytes))
		} else {
			req, err = http.NewRequest(method, url, nil)
		}
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", JsonContentType)
		resp, err = s.getClient().Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusUnauthorized {
			break
		}
		drainBody(resp)
		s.clientMu.Lock()
		s.httpClient = getHttpClient(s.clientID, s.config.Username, s.config.Password, s.BaseURL, s.transport, s.config.VerifyTLS)
		s.clientMu.Unlock()
	}
	return resp, err
}

func (s *Site) doPost(url string, body io.Reader) (*http.Response, error) {
	return s.doRequest(http.MethodPost, url, body)
}

func (s *Site) doPut(url string, body io.Reader) (*http.Response, error) {
	return s.doRequest(http.MethodPut, url, body)
}

func (s *Site) doGet(url string) (*http.Response, error) {
	return s.doRequest(http.MethodGet, url, nil)
}

func (s *Site) ResetAntiPassback(userID int) error {
	jsonBytes, _ := json.Marshal(map[string]int{"userId": userID})
	resp, err := s.doPost(fmt.Sprintf("%s/api/v1/commands/antipassback/reset", s.BaseURL), bytes.NewReader(jsonBytes))
	if err != nil {
		return err
	}
	defer drainBody(resp)
	if resp.StatusCode != 200 {
		return errors.New("unable to reset anti passback")
	}
	return nil
}

func (s *Site) ActivateUser(userID int) error {
	return s.UpdateUserInfo(userID, map[string]any{
		"ExpiryDate": GetTomorrow(),
	})
}

func (s *Site) DeactivateUser(userID int) error {
	return s.UpdateUserInfo(userID, map[string]any{
		"ExpiryDate": GetYesterday(),
	})
}

func (s *Site) UpdateUserInfo(userID int, info map[string]any) error {
	info["Id"] = userID
	if _, ok := info["ExpiryDate"]; !ok {
		s.stateLock.RLock()
		user := s.Users[userID]
		s.stateLock.RUnlock()
		if user == nil {
			return errors.New("invalid user")
		}
		info["ExpiryDate"] = user.Expiry
	}
	jsonBytes, err := json.Marshal(info)
	if err != nil {
		return err
	}
	resp, err := s.doPut(fmt.Sprintf("%s/api/v1/users/%d", s.BaseURL, userID), bytes.NewReader(jsonBytes))
	if err != nil {
		return err
	}
	defer drainBody(resp)
	if resp.StatusCode != 200 {
		s.logger.Error("Unable to update user", "Status", resp.StatusCode)
		return errors.New("unable to update user info")
	}
	return s.UpdateUser(userID)
}

func (s *Site) ChangeUserDepartment(userID, departmentID int) error {
	s.stateLock.RLock()
	newDepartment, ok := s.Departments[departmentID]
	s.stateLock.RUnlock()
	if !ok {
		return fmt.Errorf("department not found: %d", departmentID)
	}
	jsonBytes, err := json.Marshal(newDepartment)
	if err != nil {
		return err
	}
	resp, err := s.doPut(fmt.Sprintf("%s/api/v1/users/%d/departments", s.BaseURL, userID), bytes.NewReader(jsonBytes))
	if err != nil {
		return err
	}
	defer drainBody(resp)
	if resp.StatusCode != 204 {
		s.logger.Error("Unable to update user department", "Status", resp.StatusCode)
		return errors.New("unable to update user department")
	}
	return s.UpdateUser(userID)
}

func (s *Site) UpdateUserAccessLevels(userID int, accesslevels []int) error {
	return s.putPermissionSet(userID, Permission{
		AccessLevels:          accesslevels,
		IndividualPermissions: []AccessLevel{},
	})
}

// putPermissionSet replaces the user's whole permission set in Net2.
func (s *Site) putPermissionSet(userID int, permissions any) error {
	jsonBytes, err := json.Marshal(permissions)
	if err != nil {
		return err
	}
	resp, err := s.doPut(fmt.Sprintf("%s/api/v1/users/%d/doorpermissionset", s.BaseURL, userID), bytes.NewReader(jsonBytes))
	if err != nil {
		return err
	}
	defer drainBody(resp)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		s.logger.Error("Unable to update user access level", "Status", resp.StatusCode)
		return errors.New("unable to update user info")
	}
	return s.UpdateUser(userID)
}

func (s *Site) UpdateUserAccessLevel(userID int, accesslevel int) error {
	var newAccessLevel []int
	if accesslevel == -1 {
		newAccessLevel = []int{0}
	} else {
		newAccessLevel = []int{accesslevel}
	}
	return s.UpdateUserAccessLevels(userID, newAccessLevel)
}

func (s *Site) SetUserAccessLevel(userID int, accesslevel int) error {
	newLevels := []int{accesslevel}
	return s.UpdateUserAccessLevels(userID, newLevels)
}

// permissionSet is a user's permission set as held by Net2.  Everything other
// than the access level IDs is kept as raw JSON, so that it survives being
// written back.
type permissionSet struct {
	raw          map[string]json.RawMessage
	accessLevels []int
}

func (p *permissionSet) MarshalJSON() ([]byte, error) {
	levels, err := json.Marshal(p.accessLevels)
	if err != nil {
		return nil, err
	}
	out := maps.Clone(p.raw)
	out["accessLevels"] = levels
	return json.Marshal(out)
}

// removeIndividual removes any individual permissions for the given area.
func (p *permissionSet) removeIndividual(areaID int) error {
	raw, ok := p.raw["individualPermissions"]
	if !ok {
		return nil
	}
	var permissions []json.RawMessage
	if err := json.Unmarshal(raw, &permissions); err != nil {
		return fmt.Errorf("unable to unmarshal individual permissions: %w", err)
	}
	kept := make([]json.RawMessage, 0, len(permissions))
	for _, permission := range permissions {
		var area struct {
			ID int `json:"id"`
		}
		if err := json.Unmarshal(permission, &area); err != nil {
			return fmt.Errorf("unable to unmarshal individual permission: %w", err)
		}
		if area.ID != areaID {
			kept = append(kept, permission)
		}
	}
	updated, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	p.raw["individualPermissions"] = updated
	return nil
}

func (s *Site) getPermissionSet(userID int) (*permissionSet, error) {
	resp, err := s.doGet(fmt.Sprintf("%s/api/v1/users/%d/doorpermissionset", s.BaseURL, userID))
	if err != nil {
		return nil, err
	}
	defer drainBody(resp)
	if resp.StatusCode != http.StatusOK {
		s.logger.Error("Unable to get permissions", "Status", resp.StatusCode, "User", userID)
		return nil, errors.New("unable to get user permissions")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	permissions := &permissionSet{}
	if err := json.Unmarshal(body, &permissions.raw); err != nil {
		return nil, fmt.Errorf("unable to unmarshal user permissions: %w", err)
	}
	if err := json.Unmarshal(permissions.raw["accessLevels"], &permissions.accessLevels); err != nil {
		return nil, fmt.Errorf("unable to unmarshal user access levels: %w", err)
	}
	if permissions.accessLevels == nil {
		return nil, errors.New("user permissions have no access levels")
	}
	return permissions, nil
}

// RemoveUserAccessLevel removes one access level, leaving the rest of the
// user's permissions as they currently are in Net2.
func (s *Site) RemoveUserAccessLevel(userID int, accesslevel int) error {
	if s.GetUser(userID) == nil {
		return errors.New("invalid user")
	}
	permissions, err := s.getPermissionSet(userID)
	if err != nil {
		return err
	}
	if slices.Contains(permissions.accessLevels, accesslevel) {
		permissions.accessLevels = lo.Without(permissions.accessLevels, accesslevel)
	} else if accesslevel >= areaIDOffset {
		// Areas are listed alongside access levels, and are held by users
		// as individual permissions.
		if err := permissions.removeIndividual(accesslevel - areaIDOffset); err != nil {
			return err
		}
	}
	return s.putPermissionSet(userID, permissions)
}

// AddUserAccessLevel adds one access level, leaving the rest of the user's
// permissions as they currently are in Net2.
func (s *Site) AddUserAccessLevel(userID int, accesslevel int) error {
	if s.GetUser(userID) == nil {
		return errors.New("invalid user")
	}
	permissions, err := s.getPermissionSet(userID)
	if err != nil {
		return err
	}
	if !slices.Contains(permissions.accessLevels, accesslevel) {
		permissions.accessLevels = append(permissions.accessLevels, accesslevel)
	}
	return s.putPermissionSet(userID, permissions)
}

// SequenceDoor opens each door in turn, pausing after each one.  It stops at
// the first door that fails to open, so that doors which depend on an earlier
// one (such as interlocked doors) are not opened without it.
func (s *Site) SequenceDoor(items ...DoorSequenceItem) {
	for _, item := range items {
		if err := s.openSequenceItem(item); err != nil {
			return
		}
		time.Sleep(item.Time)
	}
}

// StartDoorSequence opens the first door, returning an error if that fails,
// then carries on with the rest of the sequence in the background.
func (s *Site) StartDoorSequence(items ...DoorSequenceItem) error {
	if len(items) == 0 {
		return nil
	}
	if err := s.openSequenceItem(items[0]); err != nil {
		return err
	}
	if len(items) > 1 {
		go func() {
			time.Sleep(items[0].Time)
			s.SequenceDoor(items[1:]...)
		}()
	}
	return nil
}

func (s *Site) openSequenceItem(item DoorSequenceItem) error {
	var err error
	if item.OpenTime > 0 {
		err = s.OpenDoorWithRelay(item.Door, false, item.OpenTime)
	} else {
		err = s.OpenDoor(item.Door)
	}
	if err != nil {
		slog.Error("Unable to open door in sequence, stopping", "error", err, "Site", s.Name, "Door", item.Door)
	}
	return err
}

func (s *Site) UpdateUserNameAndExpiryAndAccessLevel(userid int, firstname string, surname string, expiry time.Time, level int) error {
	err := s.UpdateUserInfo(userid, map[string]any{
		"FirstName":  firstname,
		"LastName":   surname,
		"ExpiryDate": expiry,
	})
	if err != nil {
		return err
	}
	err = s.UpdateUserAccessLevel(userid, level)
	if err != nil {
		return err
	}
	return nil
}

func (s *Site) UpdateAll() {
	slog.Debug("Starting full update", "Site", s.Name)
	s.updateLock.Lock()
	defer s.updateLock.Unlock()
	var err error
	start := time.Now()
	complete := true
	err = s.UpdateAccessLevels()
	if err != nil {
		complete = false
		slog.Error("Error updating access levels", "error", err, "Site", s.Name)
	} else {
		slog.Debug("Updated access levels", "Site", s.Name)
	}
	err = s.UpdateDoors()
	if err != nil {
		complete = false
		slog.Error("Error updating doors", "error", err, "Site", s.Name)
	} else {
		slog.Debug("Updated doors", "Site", s.Name)
	}
	err = s.UpdateDepartments()
	if err != nil {
		complete = false
		slog.Error("Error updating departments", "error", err, "Site", s.Name)
	} else {
		slog.Debug("Updated departments", "Site", s.Name)
	}
	err = s.UpdateUsers()
	if err != nil {
		complete = false
		slog.Error("Error updating users", "error", err, "Site", s.Name)
	} else {
		slog.Debug("Updated users", "Site", s.Name)
	}
	total := time.Now().Sub(start).Milliseconds()
	if !complete {
		slog.Warn("Full update failed", "Site", s.Name, "Total (ms)", total)
	} else {
		slog.Debug("Full update completed", "Site", s.Name, "Total (ms)", total)
		s.stateLock.Lock()
		s.LastPolled = time.Now()
		s.stateLock.Unlock()
	}
}

// getLocalFieldName resolves the configured local ID field name to the
// Net2 query-field identifier used in user queries; without it every user
// query would be invalid SQL, so callers must treat failure as fatal.
func (s *Site) getLocalFieldName() (string, error) {
	if s.localIDFieldName == "" {
		return "", errors.New("local ID field name is not configured")
	}
	resp, err := s.doGet(fmt.Sprintf("%s%s", s.BaseURL, "/api/v1/users/customfieldnames"))
	if err != nil {
		return "", err
	}
	defer drainBody(resp)
	bodyData, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		s.logger.Error("Unable to get custom fields", "Status", resp.StatusCode, "URL", resp.Request.URL.String())
		return "", fmt.Errorf("custom field names request failed with status %d", resp.StatusCode)
	}
	fields := []*CustomFieldDefinition{}
	if err := json.Unmarshal(bodyData, &fields); err != nil {
		return "", fmt.Errorf("unable to unmarshal custom fields: %w", err)
	}
	for index := range fields {
		if fields[index].Name == s.localIDFieldName {
			if fields[index].ID == 1 || fields[index].ID == 2 {
				return fmt.Sprintf("%s%d_%s", "Field", fields[index].ID, "100"), nil
			} else if fields[index].ID == 6 || fields[index].ID == 7 {
				return fmt.Sprintf("%s%d_%s", "Field", fields[index].ID, "60"), nil
			} else if fields[index].ID == 13 {
				return fmt.Sprintf("%s%d_%s", "Field", fields[index].ID, "Memo"), nil
			}
			return fmt.Sprintf("%s%d_%s", "Field", fields[index].ID, "50"), nil
		}
	}
	return "", fmt.Errorf("local ID field %q not found in Net2 custom fields", s.localIDFieldName)
}

// UpdateUser refreshes a single cached user, leaving all others untouched.
// The user is dropped from the cache if Net2 no longer reports them as active.
func (s *Site) UpdateUser(userID int) error {
	updates, err := s.fetchUsers(fmt.Sprintf("SELECT *, %s as LocalID FROM UsersEx WHERE userID=%d AND Active=1", s.LocalIDField, userID))
	if err != nil {
		return err
	}
	// Published maps are never mutated, so change a copy.  The copy is taken
	// under the write lock so concurrent updates cannot overwrite each other.
	s.stateLock.Lock()
	defer s.stateLock.Unlock()
	users := make(map[int]*User, len(s.Users)+1)
	maps.Copy(users, s.Users)
	delete(users, userID)
	if user, ok := updates[userID]; ok {
		users[userID] = user
	}
	s.Users = users
	return nil
}

func (s *Site) UpdateUsers() error {
	users, err := s.fetchUsers(fmt.Sprintf("SELECT *, %s as LocalID FROM UsersEx WHERE Active=1", s.LocalIDField))
	if err != nil {
		return err
	}
	// Publish the fresh map wholesale: entries that no longer appear in
	// the query (e.g. users deactivated or removed on the Net2 side) must
	// not linger in the cache.  Readers may hold on to the previous map,
	// which stays valid because published maps are never mutated.
	s.stateLock.Lock()
	s.Users = users
	s.stateLock.Unlock()
	return nil
}

// fetchUsers runs a user query against Net2 and returns the resulting users
// keyed by ID, without touching the cache.
func (s *Site) fetchUsers(query string) (map[int]*User, error) {
	resp, err := s.doGet(fmt.Sprintf("%s/api/v1/customquery/querydb?query=%s", s.BaseURL, url.QueryEscape(query)))
	if err != nil {
		return nil, err
	}
	bodyData, _ := io.ReadAll(resp.Body)
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		s.logger.Error("Unable to pull users", "Status", resp.StatusCode, "URL", resp.Request.URL.String())
		return nil, errors.New("unable to update user info")
	}
	data := []*userSQLQuery{}
	err = json.Unmarshal(bodyData, &data)
	if err != nil {
		return nil, err
	}
	updates := make(map[int]*User, len(data))
	for id := range data {
		user := &User{
			GUID:              data[id].UserGUID,
			ID:                data[id].ID,
			FirstName:         data[id].Firstname,
			Surname:           data[id].Surname,
			PIN:               data[id].PIN,
			Departments:       []Department{{ID: data[id].DepartmentID, Name: data[id].DepartmentName}},
			LastKnownLocation: data[id].LastLocation,
		}
		if updatedTime, err := time.ParseInLocation("2006-01-02T15:04:05", data[id].ActivateDate, time.Local); err == nil {
			user.Activated = updatedTime
		} else {
			user.Activated, _ = time.Parse("2006-01-02", "0001-01-01")
		}
		if updatedTime, err := time.ParseInLocation("2006-01-02T15:04:05", data[id].ExpiryDate, time.Local); err == nil {
			user.Expiry = updatedTime
		} else {
			user.Expiry, _ = time.Parse("2006-01-02", "0001-01-01")
		}
		if updatedTime, err := time.ParseInLocation("2006-01-02T15:04:05", data[id].LastAccessTime, time.Local); err == nil {
			user.LastUpdated = updatedTime
		} else {
			user.LastUpdated, _ = time.Parse("2006-01-02", "0001-01-01")
		}
		if strings.HasPrefix(data[id].AccessLevelName, "Individual: ") {
			user.AccessLevels = s.getExactAccessLevel(data[id])
		} else {
			user.AccessLevels = []string{data[id].AccessLevelName}
		}
		user.LocalID = data[id].LocalID
		updates[user.ID] = user
	}
	return updates, nil
}

func (s *Site) getExactAccessLevel(data *userSQLQuery) []string {
	resp, err := s.doGet(fmt.Sprintf("%s%s%d%s", s.BaseURL, "/api/v1/users/", data.ID, "/doorpermissionset"))
	if err != nil {
		slog.Error("Unable to get exact permissions", "error", err)
		return []string{data.AccessLevelName}
	}
	bodyData, _ := io.ReadAll(resp.Body)
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		s.logger.Error("Unable to get permissions", "Status", resp.StatusCode, "URL", resp.Request.URL.String())
		return []string{data.AccessLevelName}
	}
	permissions := Permission{}
	err = json.Unmarshal(bodyData, &permissions)
	if err != nil {
		return []string{data.AccessLevelName}
	}
	accessLevels := make([]string, 0)
	s.stateLock.RLock()
	defer s.stateLock.RUnlock()
	for index := range permissions.AccessLevels {
		if s.AccessLevels[permissions.AccessLevels[index]] != nil {
			accessLevels = append(accessLevels, s.AccessLevels[permissions.AccessLevels[index]].Name)
		} else {
			slog.Debug("Discarding invalid access level", "Site", s.Name, "Access Level ID", permissions.AccessLevels[index], "User", data.Firstname+" "+data.Surname)
		}
	}
	for index := range permissions.IndividualPermissions {
		if area := s.AccessLevels[areaIDOffset+permissions.IndividualPermissions[index].ID]; area != nil {
			accessLevels = append(accessLevels, area.Name)
		} else {
			slog.Debug("Discarding invalid access level", "Site", s.Name, "Idv Perm ID", permissions.IndividualPermissions[index].ID, "User", data.Firstname+" "+data.Surname)
		}
	}
	return accessLevels
}

func (s *Site) UpdateAccessLevels() error {
	levels, err := s.updateLevels()
	if err != nil {
		return err
	}
	areas, err := s.updateAreas()
	if err != nil {
		return err
	}
	s.stateLock.Lock()
	s.AccessLevels = lo.Assign(levels, areas)
	s.stateLock.Unlock()
	return nil
}

func (s *Site) updateLevels() (map[int]*AccessLevel, error) {
	resp, err := s.doGet(fmt.Sprintf("%s%s", s.BaseURL, "/api/v1/accesslevels"))
	if err != nil {
		return nil, err
	}
	bodyData, _ := io.ReadAll(resp.Body)
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		s.logger.Error("Unable to pull access levels", "Status", resp.StatusCode, "URL", resp.Request.URL.String())
		return nil, errors.New("unable to pull access levels")
	}
	accesslevels := []*AccessLevel{}
	err = json.Unmarshal(bodyData, &accesslevels)
	if err != nil {
		return nil, err
	}
	return lo.SliceToMap(accesslevels, func(item *AccessLevel) (int, *AccessLevel) {
		return item.ID, item
	}), nil
}

func (s *Site) updateAreas() (map[int]*AccessLevel, error) {
	resp, err := s.doGet(fmt.Sprintf("%s%s", s.BaseURL, "/api/v1/accesslevels/areas"))
	if err != nil {
		return nil, err
	}
	bodyData, _ := io.ReadAll(resp.Body)
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		s.logger.Error("Unable to pull access levels", "Status", resp.StatusCode, "URL", resp.Request.URL.String())
		return nil, errors.New("unable to pull access levels")
	}
	accesslevels := []*Area{}
	err = json.Unmarshal(bodyData, &accesslevels)
	if err != nil {
		return nil, err
	}
	moo := lo.SliceToMap[*Area, int, *AccessLevel](accesslevels, func(item *Area) (int, *AccessLevel) {
		return areaIDOffset + item.ID, &AccessLevel{ID: areaIDOffset + item.ID, Name: "Idv: " + item.Name}
	})
	return moo, nil
}

func (s *Site) UpdateDoors() error {
	doors, err := s.getDoors()
	if err != nil {
		return err
	}
	doorStatus, err := s.getDoorStatus()
	if err != nil {
		return err
	}
	doorMap := lo.SliceToMap(doors, func(item *Door) (uint64, *Door) {
		item.StatusFlag = doorStatus[int(item.ID)]
		item.AlarmStatus = item.StatusFlag & DoorStatus_IntruderAlarm
		return item.ID, item
	})
	lo.ForEach(s.config.MonitoredDoors, func(item config.MonitoredDoor, index int) {
		if val, ok := doorMap[uint64(item.ID)]; ok {
			val.AlarmZone = item.Zone
		}
	})
	s.stateLock.Lock()
	s.Doors = doorMap
	s.stateLock.Unlock()
	return nil
}

func (s *Site) getDoors() ([]*Door, error) {
	resp, err := s.doGet(fmt.Sprintf("%s/api/v1/doors", s.BaseURL))
	if err != nil {
		return nil, err
	}
	bodyData, _ := io.ReadAll(resp.Body)
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		s.logger.Error("Unable to pull doors", "Status", resp.StatusCode, "URL", resp.Request.URL.String())
		return nil, errors.New("unable to pull doors")
	}
	doorSlice := []*Door{}
	err = json.Unmarshal(bodyData, &doorSlice)
	if err != nil {
		return nil, err
	}
	return doorSlice, nil
}

func (s *Site) getDoorStatus() (map[int]int, error) {
	query := "SELECT Address, statusFlag FROM devices"
	resp, err := s.doGet(fmt.Sprintf("%s/api/v1/customquery/querydb?query=%s", s.BaseURL, url.QueryEscape(query)))
	if err != nil {
		return nil, err
	}
	defer drainBody(resp)
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("unable to pull device status'")
	}
	bodyData, _ := io.ReadAll(resp.Body)
	defer func() {
		_ = resp.Body.Close()
	}()
	sqlMap := []*deviceSQLQuery{}
	err = json.Unmarshal(bodyData, &sqlMap)
	if err != nil {
		return nil, err
	}
	return lo.Associate(sqlMap, func(item *deviceSQLQuery) (int, int) {
		return item.ID, item.Status
	}), nil
}

func (s *Site) UpdateDepartments() error {
	resp, err := s.doGet(fmt.Sprintf("%s%s", s.BaseURL, "/api/v1/departments"))
	if err != nil {
		return err
	}
	bodyData, _ := io.ReadAll(resp.Body)
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		s.logger.Error("Unable to update doors", "Status", resp.StatusCode, "URL", resp.Request.URL.String())
		return errors.New("unable to update doors")
	}
	departments := []*Department{}
	err = json.Unmarshal(bodyData, &departments)
	if err != nil {
		return err
	}
	departmentMap := lo.SliceToMap(departments, func(item *Department) (int, *Department) {
		return item.ID, item
	})
	s.stateLock.Lock()
	s.Departments = departmentMap
	s.stateLock.Unlock()
	return nil
}

func GetTomorrow() time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day()+1, 23, 59, 0, 0, time.Local)
}

func GetYesterday() time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day()-1, 23, 59, 0, 0, time.Local)
}
