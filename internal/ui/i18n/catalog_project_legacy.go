package i18n

const (
	KeyProjectLegacyImportUnavailable          = "project.legacy.import_unavailable"
	KeyProjectLegacyAlreadyWorkItem            = "project.legacy.already_work_item"
	KeyProjectLegacyConvertedWorkItem          = "project.legacy.converted_work_item"
	KeyProjectLegacyImportAllSummary           = "project.legacy.import_all_summary"
	KeyProjectLegacyMemoryMigrationUnavailable = "project.legacy.memory_migration_unavailable"
	KeyProjectLegacyMemoryAlreadyMigrated      = "project.legacy.memory_already_migrated"
	KeyProjectLegacyMemoryMigratedLines        = "project.legacy.memory_migrated_lines"
)

func init() {
	Register(KeyProjectLegacyImportUnavailable, "旧版项目导入不可用。", "Legacy project import is unavailable.")
	Register(KeyProjectLegacyAlreadyWorkItem, "已是工作条目 #%d", "Already work item #%d")
	Register(KeyProjectLegacyConvertedWorkItem, "已转为工作条目 #%d", "Converted to work item #%d")
	Register(KeyProjectLegacyImportAllSummary, "已导入 %d 条，跳过 %d 条", "Imported %d, skipped %d")
	Register(KeyProjectLegacyMemoryMigrationUnavailable, "旧版记忆迁移不可用。", "Legacy memory migration is unavailable.")
	Register(KeyProjectLegacyMemoryAlreadyMigrated, "记忆已迁移过", "Memory was already migrated")
	Register(KeyProjectLegacyMemoryMigratedLines, "已迁移 %d 行记忆", "Migrated %d lines of memory")
}
