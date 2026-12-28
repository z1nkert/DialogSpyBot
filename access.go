package main

import (
	"strconv"
	"strings"
)

type AccessControl struct {
	adminSet   map[int64]struct{}
	adminIDs   []int64
	allowedSet map[int64]struct{}
}

func NewAccessControl(primaryAdminID int64, rawAdminIDs string, rawAllowedIDs string) *AccessControl {
	ac := &AccessControl{
		adminSet:   make(map[int64]struct{}),
		allowedSet: make(map[int64]struct{}),
	}

	ac.addAdmin(primaryAdminID)

	for _, part := range strings.Split(rawAdminIDs, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		ac.addAdmin(id)
	}

	for _, part := range strings.Split(rawAllowedIDs, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		ac.allowedSet[id] = struct{}{}
	}

	for id := range ac.adminSet {
		ac.allowedSet[id] = struct{}{}
	}

	return ac
}

func (ac *AccessControl) addAdmin(id int64) {
	if id <= 0 {
		return
	}
	if _, exists := ac.adminSet[id]; exists {
		return
	}
	ac.adminSet[id] = struct{}{}
	ac.adminIDs = append(ac.adminIDs, id)
}

func (ac *AccessControl) IsAdmin(id int64) bool {
	_, exists := ac.adminSet[id]
	return exists
}

func (ac *AccessControl) IsAllowed(id int64) bool {
	_, exists := ac.allowedSet[id]
	return exists
}

func (ac *AccessControl) PrimaryAdminID() int64 {
	if len(ac.adminIDs) == 0 {
		return 0
	}
	return ac.adminIDs[0]
}

func (ac *AccessControl) AdminIDs() []int64 {
	out := make([]int64, len(ac.adminIDs))
	copy(out, ac.adminIDs)
	return out
}
