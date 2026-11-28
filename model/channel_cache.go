package model

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/constant"
	"github.com/TranNgocPhuongHieu/LLM-gateway/dto"
	"github.com/TranNgocPhuongHieu/LLM-gateway/logger"
	kitdto "github.com/TranNgocPhuongHieu/LLM-gateway/relaykit/dto"
	"github.com/TranNgocPhuongHieu/LLM-gateway/setting/ratio_setting"
)

var group2model2channels map[string]map[string][]int // enabled channel
var channelsIDM map[int]*Channel                     // all channels include disabled
// channel2advancedCustomConfig caches parsed Advanced Custom (type 58) configs so
// path-aware selection avoids re-parsing JSON per request. Refreshed on full sync.
var channel2advancedCustomConfig map[int]*kitdto.AdvancedCustomConfig
var channelSyncLock sync.RWMutex

type ChannelCacheFreshness struct {
	LastSuccessAt  *time.Time `json:"last_success_at"`
	LastAttemptAt  *time.Time `json:"last_attempt_at"`
	LastError      string     `json:"last_error,omitempty"`
	IsStale        bool       `json:"is_stale"`
	RecoveryActive bool       `json:"recovery_active"`
}

var (
	cacheFreshnessLock sync.RWMutex
	lastCacheSuccessAt *time.Time
	lastCacheAttemptAt *time.Time
	lastCacheError     string
)

func GetChannelCacheFreshness() ChannelCacheFreshness {
	cacheFreshnessLock.RLock()
	defer cacheFreshnessLock.RUnlock()
	stale := false
	recovery := false
	if lastCacheError != "" {
		stale = true
		recovery = lastCacheSuccessAt != nil
	}
	return ChannelCacheFreshness{
		LastSuccessAt:  lastCacheSuccessAt,
		LastAttemptAt:  lastCacheAttemptAt,
		LastError:      lastCacheError,
		IsStale:        stale,
		RecoveryActive: recovery,
	}
}

// InitChannelCache publishes a complete snapshot only after both reads succeed.
// Callers that have already committed a mutation may rely on the periodic sync
// to recover; log here so ignoring the returned error never hides a failed sync.
func InitChannelCache() (err error) {
	attemptTime := time.Now()
	cacheFreshnessLock.Lock()
	lastCacheAttemptAt = &attemptTime
	cacheFreshnessLock.Unlock()

	defer func() {
		cacheFreshnessLock.Lock()
		defer cacheFreshnessLock.Unlock()
		if err != nil {
			lastCacheError = err.Error()
			common.SysError("channel cache refresh failed; retaining last good snapshot: " + err.Error())
		} else {
			lastCacheError = ""
			lastCacheSuccessAt = &attemptTime
		}
	}()
	if !common.MemoryCacheEnabled {
		InvalidatePricingCache()

		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	newChannelId2channel := make(map[int]*Channel)
	newChannel2advancedCustomConfig := make(map[int]*kitdto.AdvancedCustomConfig)
	newRPMLimits := make(map[int]int)
	var channels []*Channel
	if err := DB.WithContext(ctx).Find(&channels).Error; err != nil {
		return fmt.Errorf("read channels: %w", err)
	}
	for _, channel := range channels {
		newChannelId2channel[channel.Id] = channel
		otherSettings := channel.GetOtherSettings()
		if channel.Type == constant.ChannelTypeAdvancedCustom {
			if config := otherSettings.AdvancedCustom; config != nil {
				newChannel2advancedCustomConfig[channel.Id] = config
			}
		}
		if otherSettings.RPMLimit > 0 {
			newRPMLimits[channel.Id] = otherSettings.RPMLimit
		}
	}
	var abilities []*Ability
	if err := DB.WithContext(ctx).Find(&abilities).Error; err != nil {
		return fmt.Errorf("read abilities: %w", err)
	}
	groups := make(map[string]bool)
	for _, ability := range abilities {
		groups[ability.Group] = true
	}
	newGroup2model2channels := make(map[string]map[string][]int)
	for group := range groups {
		newGroup2model2channels[group] = make(map[string][]int)
	}
	for _, channel := range channels {
		if channel.Status != common.ChannelStatusEnabled {
			continue // skip disabled channels
		}
		models := channel.GetModels()
		if len(models) == 0 {
			continue // an enabled channel with no models has no routes to cache
		}
		groups := strings.SplitSeq(channel.Group, ",")
		for group := range groups {
			if newGroup2model2channels[group] == nil {
				return fmt.Errorf("channel %d has a group missing from abilities", channel.Id)
			}
			for _, model := range models {
				if _, ok := newGroup2model2channels[group][model]; !ok {
					newGroup2model2channels[group][model] = make([]int, 0)
				}
				newGroup2model2channels[group][model] = append(newGroup2model2channels[group][model], channel.Id)
			}
		}
	}

	// sort by priority
	for group, model2channels := range newGroup2model2channels {
		for model, channels := range model2channels {
			sort.Slice(channels, func(i, j int) bool {
				return newChannelId2channel[channels[i]].GetPriority() > newChannelId2channel[channels[j]].GetPriority()
			})
			newGroup2model2channels[group][model] = channels
		}
	}

	channelSyncLock.Lock()
	group2model2channels = newGroup2model2channels
	//channelsIDM = newChannelId2channel
	for i, channel := range newChannelId2channel {
		if channel.ChannelInfo.IsMultiKey {
			channel.Keys = channel.GetKeys()
			if channel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
				if oldChannel, ok := channelsIDM[i]; ok {
					// 存在旧的渠道，如果是多key且轮询，保留轮询索引信息
					if oldChannel.ChannelInfo.IsMultiKey && oldChannel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
						channel.ChannelInfo.MultiKeyPollingIndex = oldChannel.ChannelInfo.MultiKeyPollingIndex
					}
				}
			}
		}
	}
	channelsIDM = newChannelId2channel
	channel2advancedCustomConfig = newChannel2advancedCustomConfig
	channelSyncLock.Unlock()
	setChannelRPMLimits(newRPMLimits)
	// Lock ordering: InvalidatePricingCache acquires updatePricingLock, and
	// GetPricing (holding updatePricingLock) nests channelSyncLock.RLock via
	// loadPricingAdvancedCustomConfigs. channelSyncLock MUST be released before
	// invalidating the pricing cache, otherwise the reversed order deadlocks.
	InvalidatePricingCache()

	common.SysLog("channels synced from database")
	return nil
}

func SyncChannelCache(frequency int) {
	for {
		time.Sleep(time.Duration(frequency) * time.Second)
		common.SysLog("syncing channels from database")
		InitChannelCache()
	}
}

func GetRandomSatisfiedChannel(
	group string,
	model string,
	retry int,
	filters []dto.ChannelFilter,
	excludedChannelIDs ...int,
) (*Channel, error) {
	// With request-scoped exclusions, exhaust the highest remaining priority
	// instead of treating the attempt number as a priority index.
	if len(excludedChannelIDs) > 0 {
		retry = 0
	}
	// if memory cache is disabled, get channel directly from database
	if !common.MemoryCacheEnabled {
		return GetChannel(group, model, retry, filters, excludedChannelIDs...)
	}

	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	// First, try to find channels with the exact model name.
	channels, _ := filterCandidateIDs(group2model2channels[group][model], model, filters)

	// If no channels found, try to find channels with the normalized model name.
	if len(channels) == 0 {
		normalizedModel := ratio_setting.RoutingMatchModelName(model)
		channels, _ = filterCandidateIDs(group2model2channels[group][normalizedModel], model, filters)
	}
	if len(excludedChannelIDs) > 0 {
		untried := make([]int, 0, len(channels))
		for _, id := range channels {
			if !slices.Contains(excludedChannelIDs, id) {
				untried = append(untried, id)
			}
		}
		channels = filterChannelsByHostAttemptLimit(untried, excludedChannelIDs)
	}
	channels = filterChannelsByRPMLimit(channels)

	if len(channels) == 0 {
		return nil, nil
	}

	if len(channels) == 1 {
		if channel, ok := channelsIDM[channels[0]]; ok {
			return channel, nil
		}
		return nil, fmt.Errorf("数据库一致性错误，渠道# %d 不存在，请联系管理员修复", channels[0])
	}

	// Cached candidate IDs are sorted by descending priority during cache sync.
	// Count priority transitions in that order instead of allocating a set and
	// sorting it for every request.
	priorityCount := 0
	sortedByPriority := true
	var previousPriority int64
	var targetPriority int64
	for _, channelId := range channels {
		channel, ok := channelsIDM[channelId]
		if !ok {
			return nil, fmt.Errorf("数据库一致性错误，渠道# %d 不存在，请联系管理员修复", channelId)
		}
		priority := channel.GetPriority()
		if priorityCount > 0 && priority > previousPriority {
			sortedByPriority = false
		}
		if priorityCount == 0 || priority != previousPriority {
			if priorityCount == retry {
				targetPriority = priority
			}
			priorityCount++
			previousPriority = priority
		}
	}
	if !sortedByPriority {
		uniquePriorities := make(map[int]bool)
		for _, channelId := range channels {
			uniquePriorities[int(channelsIDM[channelId].GetPriority())] = true
		}
		sortedUniquePriorities := make([]int, 0, len(uniquePriorities))
		for priority := range uniquePriorities {
			sortedUniquePriorities = append(sortedUniquePriorities, priority)
		}
		sort.Sort(sort.Reverse(sort.IntSlice(sortedUniquePriorities)))
		if retry >= len(sortedUniquePriorities) {
			retry = len(sortedUniquePriorities) - 1
		}
		targetPriority = int64(sortedUniquePriorities[retry])
	} else if retry >= priorityCount {
		targetPriority = previousPriority
	}

	// get the priority for the given retry number
	var sumWeight = 0
	var targetChannels []*Channel
	for _, channelId := range channels {
		if channel, ok := channelsIDM[channelId]; ok {
			if channel.GetPriority() == targetPriority {
				sumWeight += channel.GetWeight()
				targetChannels = append(targetChannels, channel)
			}
		} else {
			return nil, fmt.Errorf("数据库一致性错误，渠道# %d 不存在，请联系管理员修复", channelId)
		}
	}

	if len(targetChannels) == 0 {
		return nil, errors.New(fmt.Sprintf("no channel found, group: %s, model: %s, priority: %d", group, model, targetPriority))
	}

	// smoothing factor and adjustment
	smoothingFactor := 1
	smoothingAdjustment := 0

	if sumWeight == 0 {
		// when all channels have weight 0, set sumWeight to the number of channels and set smoothing adjustment to 100
		// each channel's effective weight = 100
		sumWeight = len(targetChannels) * 100
		smoothingAdjustment = 100
	} else if sumWeight/len(targetChannels) < 10 {
		// when the average weight is less than 10, set smoothing factor to 100
		smoothingFactor = 100
	}

	// Calculate the total weight of all channels up to endIdx
	totalWeight := sumWeight * smoothingFactor

	// Generate a random value in the range [0, totalWeight)
	randomWeight := rand.Intn(totalWeight)

	// Find a channel based on its weight
	for _, channel := range targetChannels {
		randomWeight -= channel.GetWeight()*smoothingFactor + smoothingAdjustment
		if randomWeight < 0 {
			return channel, nil
		}
	}
	// return null if no channel is not found
	return nil, errors.New("channel not found")
}

func CacheGetChannel(id int) (*Channel, error) {
	if !common.MemoryCacheEnabled {
		return GetChannelById(id, true)
	}
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	c, ok := channelsIDM[id]
	if !ok {
		return nil, fmt.Errorf("渠道# %d，已不存在", id)
	}
	return c, nil
}

func CacheGetChannelInfo(id int) (*ChannelInfo, error) {
	if !common.MemoryCacheEnabled {
		channel, err := GetChannelById(id, true)
		if err != nil {
			return nil, err
		}
		return &channel.ChannelInfo, nil
	}
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	c, ok := channelsIDM[id]
	if !ok {
		return nil, fmt.Errorf("渠道# %d，已不存在", id)
	}
	return &c.ChannelInfo, nil
}

func CacheUpdateChannel(channel *Channel) {
	if !common.MemoryCacheEnabled {
		return
	}
	channelSyncLock.Lock()
	if channel == nil {
		channelSyncLock.Unlock()
		return
	}

	if channelsIDM == nil {
		channelsIDM = make(map[int]*Channel)
	}
	if oldChannel, ok := channelsIDM[channel.Id]; ok {
		logger.LogDebug(nil, "CacheUpdateChannel before: id=%d, name=%s, status=%d, polling_index=%d", channel.Id, channel.Name, channel.Status, oldChannel.ChannelInfo.MultiKeyPollingIndex)
	}
	channelsIDM[channel.Id] = channel
	setChannelRPMLimit(channel.Id, channel.GetOtherSettings().RPMLimit)
	if channel2advancedCustomConfig == nil {
		channel2advancedCustomConfig = make(map[int]*kitdto.AdvancedCustomConfig)
	}
	delete(channel2advancedCustomConfig, channel.Id)
	if channel.Type == constant.ChannelTypeAdvancedCustom {
		if config := channel.GetOtherSettings().AdvancedCustom; config != nil {
			channel2advancedCustomConfig[channel.Id] = config
		}
	}
	logger.LogDebug(nil, "CacheUpdateChannel after: id=%d, name=%s, status=%d, polling_index=%d", channel.Id, channel.Name, channel.Status, channel.ChannelInfo.MultiKeyPollingIndex)
	// Lock ordering: do NOT hold channelSyncLock while calling
	// InvalidatePricingCache. GetPricing acquires updatePricingLock first and then
	// channelSyncLock.RLock (via loadPricingAdvancedCustomConfigs); acquiring
	// updatePricingLock while holding channelSyncLock would be an AB-BA deadlock.
	channelSyncLock.Unlock()
	InvalidatePricingCache()
}
