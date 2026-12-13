package dshbot

import (
	"whaleisle/internal/desktop/avatarimage"
	"whaleisle/internal/desktop/pluginrpc"
	"whaleisle/internal/desktop/proactive"
	assiststore "whaleisle/internal/store/assistant"
	"whaleisle/internal/store/session"
)

type BotAvatarModel struct {
	OnChooseImage, OnApplyImageCrop, OnCancelImageCrop            func()
	OnImageCropChange                                             func(avatarimage.Crop)
	State                                                         AvatarSnapshot
	HostLabel                                                     string
	OnRefresh, OnReview, OnConfirm, OnDismiss, OnDiscard, OnAdopt func()
	OnChange                                                      func(pluginrpc.DshbotAvatarValues)
	OnAcknowledge                                                 func(bool)
}

type BotCapabilityModel struct {
	State                                                CapabilitySnapshot
	HostLabel                                            string
	OnRefresh, OnReview, OnConfirm, OnDismiss, OnDiscard func()
	OnChange                                             func(group, field, value string)
	OnAcknowledge                                        func(bool)
}

type BotCreateModel struct {
	State                                                                 BotCreateSnapshot
	HostLabel                                                             string
	ModelOptions                                                          []session.ModelOption
	ModelsKnown                                                           bool
	Workspaces                                                            []session.WorkspaceRow
	WorkspacesKnown                                                       bool
	OnSelectModel                                                         func(pluginrpc.DshbotRouteModel)
	OnRefresh, OnStart, OnReview, OnConfirm, OnDismiss, OnDiscard, OnOpen func()
	OnChange                                                              func(field, value string)
	OnAcknowledge                                                         func(bool)
	OnAdopt                                                               func(id string)
}

type BotDeleteModel struct {
	State                                    BotDeleteSnapshot
	HostLabel, SourceID                      string
	OnRefresh, OnReview, OnConfirm, OnCancel func()
	OnIdentity                               func(id, name string)
	OnAcknowledge                            func(bool)
}

type BotDuplicateModel struct {
	State                                                         BotDuplicateSnapshot
	HostLabel, SourceID                                           string
	OnRefresh, OnStart, OnReview, OnConfirm, OnDismiss, OnDiscard func()
	OnChange                                                      func(field, value string)
	OnAcknowledge, OnAcknowledgeExecution                         func(bool)
	OnOpen                                                        func(id string)
}

type BotMemoryModel struct {
	State                                                MemorySnapshot
	HostLabel                                            string
	OnRefresh, OnReview, OnConfirm, OnDismiss, OnDiscard func()
	OnTrack, OnChange, OnSearch                          func(string)
	OnEdit, OnDelete                                     func(int)
}

type BotMemoryReviewModel struct {
	State                                                MemoryReviewSnapshot
	HostLabel                                            string
	OnRefresh, OnReview, OnConfirm, OnDismiss, OnDiscard func()
	OnChange, OnAcknowledge                              func(bool)
}

type BotNotifyModel struct {
	State                                                         NotifySnapshot
	HostLabel                                                     string
	OnRefresh, OnReview, OnConfirm, OnDismiss, OnDiscard, OnAdopt func()
	OnChange, OnAcknowledge                                       func(bool)
}

type BotObjectiveModel struct {
	State                           ObjectiveSnapshot
	HostLabel                       string
	OnRefresh, OnConfirm, OnDismiss func()
	OnReview                        func(string)
}

type BotObjectiveConfigModel struct {
	State                                                ObjectiveConfigSnapshot
	HostLabel                                            string
	OnRefresh, OnReview, OnConfirm, OnDismiss, OnDiscard func()
	OnChange                                             func(pluginrpc.DshbotObjectiveConfigDraft)
	OnAcknowledge                                        func(bool)
}

type BotRouteModel struct {
	State                                                         RouteSnapshot
	HostLabel                                                     string
	OnRefresh, OnReview, OnConfirm, OnDismiss, OnDiscard, OnAdopt func()
	OnChange                                                      func(pluginrpc.DshbotRouteValues)
	OnAcknowledge                                                 func(bool)
}

type BotSenderPolicyModel struct {
	State                                                         SenderPolicySnapshot
	HostLabel                                                     string
	OnRefresh, OnReview, OnConfirm, OnDismiss, OnDiscard, OnAdopt func()
	OnChange                                                      func(pluginrpc.DshbotSenderPolicyValues)
	OnAcknowledge, OnExpansionAcknowledge                         func(bool)
}

type BotTextProfileModel struct {
	State                                                         TextProfileSnapshot
	HostLabel                                                     string
	OnRefresh, OnReview, OnConfirm, OnDismiss, OnDiscard, OnAdopt func()
	OnChange                                                      func(pluginrpc.DshbotTextProfileValues)
	OnAcknowledge                                                 func(bool)
}

type BotVisibilityModel struct {
	State                          BotVisibilitySnapshot
	HostLabel                      string
	OnRefresh, OnConfirm, OnCancel func()
	OnShowHidden                   func(bool)
	OnReview, OnAdopt              func(id, session string)
	OnAcknowledge                  func(bool)
}

type ContactsModel struct {
	State      ContactSnapshot
	Activity   map[string]ContactActivity
	OnMarkRead func(id string, throughSeq int)
	OnRefresh  func()
	OnChange   func(field, value string)
	OnAction   func(pluginrpc.DshbotContactCommand)
}

type ProactiveModel struct {
	Open, Busy                                             bool
	Error, LoadError                                       string
	Title, Description, Selected                           string
	State                                                  proactive.Snapshot
	OnToggle, OnCreate                                     func()
	OnEdit                                                 func(string, string)
	OnSelect, OnCancel                                     func(string)
	OnDecide                                               func(string, string)
	CanRun                                                 bool
	WorkingDirectory                                       string
	OnRun                                                  func(string, bool)
	OnInspect, OnComplete, OnOpenSession, OnCancelSchedule func(string)
	OnSchedule                                             func(string, string, string)
	Autonomy                                               int
	OnAutonomy                                             func(int)
	SourceRepository, SourceError                          string
	SourceBusy                                             bool
	OnSourceEdit                                           func(string)
	OnSourceAdd                                            func()
	OnSourceToggle                                         func(string, bool)
	OnSourceRefresh                                        func(string)
	OnNoticeOpen                                           func(proactive.Notice)
	OnNoticeRead, OnNoticeRetry                            func(string)
	DeliveryRoutes                                         []proactive.DeliveryRoute
	DeliveryError                                          string
	DeliveryBusy                                           bool
	OnDeliveryRefresh                                      func()
	OnDelivery                                             func(string, string, string)
}

type RoomCreateModel struct {
	State                                                                 RoomCreateSnapshot
	HostLabel                                                             string
	Workspaces                                                            []session.WorkspaceRow
	WorkspacesKnown                                                       bool
	OnRefresh, OnStart, OnReview, OnConfirm, OnDismiss, OnDiscard, OnOpen func()
	OnChange                                                              func(field, value string)
	OnMember                                                              func(id string)
	OnAcknowledge                                                         func(bool)
	OnAdopt                                                               func(id string)
}

type RoomEditModel struct {
	State                                                                  RoomEditSnapshot
	HostLabel                                                              string
	OnRefresh, OnStart, OnReview, OnConfirm, OnDismiss, OnDiscard, OnAdopt func()
	OnChange                                                               func(field, value string)
	OnMember                                                               func(id string)
	OnAcknowledge                                                          func(bool)
}

type RoomRuntimeModel struct {
	State     RoomRuntimeSnapshot
	HostLabel string
	OnRefresh func()
	OnOpen    func(sessionID string)
}

type RoutineCreateModel struct {
	State                                                                   RoutineCreateSnapshot
	HostLabel, BotName                                                      string
	Routines                                                                []pluginrpc.DshbotRoutine
	OnAcknowledgeWatch                                                      func(bool)
	OnStart, OnReview, OnConfirm, OnDismiss, OnDiscard, OnRebase, OnRefresh func()
	OnChange                                                                func(field, value string)
	OnAdopt                                                                 func(id string)
}

type RoutineModel struct {
	Notify                                             BotNotifyModel
	Avatar                                             BotAvatarModel
	SenderPolicy                                       BotSenderPolicyModel
	TextProfile                                        BotTextProfileModel
	Route                                              BotRouteModel
	ObjectiveConfig                                    BotObjectiveConfigModel
	MemoryReview                                       BotMemoryReviewModel
	Capabilities                                       BotCapabilityModel
	Objective                                          BotObjectiveModel
	Memory                                             BotMemoryModel
	State                                              RoutineSnapshot
	HostLabel                                          string
	OnRefresh, OnEdit, OnDiscard, OnConfirm, OnDismiss func()
	OnSelect                                           func(string)
	OnChange                                           func(field, value string)
	OnReview                                           func(action string)
	OnAcknowledgeWatch                                 func(bool)
	OnPrepareTrigger, OnConfirmTrigger, OnCloseTrigger func()
	OnAcknowledgeTrigger                               func(bool)
	OnCopyTrigger                                      func(string)
	TriggerMaterial                                    func() (string, string)
	TriggerUnavailable                                 string
}

type TaskModel struct {
	State     TaskControlSnapshot
	OnRefresh func()
	OnSelect  func(string)
	OnReview  func(action, taskID string)
	OnConfirm func()
	OnDismiss func()
}

type WhalePreferencesModel struct {
	State         assiststore.WhalePreferencesSnapshot
	OnRefresh     func()
	OnEdit        func(pluginrpc.WhaleModelRoute, bool)
	OnSave        func(string)
	OnToggleSkill func(string, bool)
}

type WhaleSettingsModel struct {
	Preferences                                  WhalePreferencesModel
	State                                        assiststore.WhaleSettingsSnapshot
	OnRefresh                                    func()
	OnEdit                                       func(field, value string)
	OnMemorySearch                               func(query string)
	OnRestore                                    func(field string)
	OnSave                                       func(action string)
	OnReviewClear, OnCancelClear, OnConfirmClear func()
}

type WhaleTasksModel struct {
	State                                                  assiststore.WhaleTaskSnapshot
	OnRefresh, OnStart, OnPickFiles, OnAuthorize, OnRevoke func()
	OnEdit                                                 func(string, string)
	OnControl                                              func(string, string)
	OnOpenSession                                          func(string)
}

type PanelModel struct {
	RoomCreate                RoomCreateModel
	BotVisibility             BotVisibilityModel
	Contacts                  ContactsModel
	BotCreate                 BotCreateModel
	BotDelete                 BotDeleteModel
	BotDuplicate              BotDuplicateModel
	RoomEdit                  RoomEditModel
	RoomRuntime               RoomRuntimeModel
	RoutineCreate             RoutineCreateModel
	Routines                  RoutineModel
	WhaleSettings             WhaleSettingsModel
	WhaleTasks                WhaleTasksModel
	Proactive                 ProactiveModel
	Tasks                     TaskModel
	ThemeID                   string
	SystemDark                bool
	Mode                      assiststore.Mode
	WhaleEnabled              bool
	DshbotEnabled             bool
	WhaleVendorPresent        bool
	DshbotVendorPresent       bool
	HarnessReady              bool
	Busy                      bool
	LastWebViewURL            string
	LastNativeAction          string
	LastErr                   string
	SessionID                 string
	History                   []assiststore.Turn
	Draft                     *string
	OnClose                   func()
	OnSetMode                 func(mode assiststore.Mode)
	OnToggleWhale             func(enabled bool)
	OnToggleDshbot            func(enabled bool)
	OnOpenModeWeb             func() // opens WebView for current Mode
	OnOpenWhaleWeb            func()
	OnOpenDshbotWeb           func()
	OnNativePrompt            func(text string)
	OnOpenSession             func(sessionID string)
	OnWhaleEnsure             func()
	OnWhaleCatalog            func()
	OnWhalePetChat            func(text string)
	OnWhalePetState           func()
	OnWhalePetLook            func()
	OnDshbotDescribe          func()
	OnDshbotCatalog           func()
	OnDshbotActivity          func()
	OnDshbotRefreshRoster     func()
	OnDshbotOpenRosterSession func(botID string)
	OnDshbotSelect            func(botID string)
	DshbotSelectedID          string
	DshbotRoster              []Row
	DshbotRosterFetched       string
	PluginRPCBusy             bool
	PluginRPCDetail           string
	BotNotificationStatus     string
}
