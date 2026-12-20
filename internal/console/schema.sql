
CREATE TABLE `device_change_record` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`device_id` text NOT NULL,
	`type` integer NOT NULL,
	`change_content` text,
	`created_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`updated_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`deleted_at` text
);

CREATE INDEX `device_change_record_updated_at_idx` ON `device_change_record` (`updated_at`);
CREATE TABLE `device_guest_os_hardware` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`device_id` text NOT NULL,
	`guest_os_id` text NOT NULL,
	`disk_info` text,
	`memory_info` text,
	`board_info` text,
	`cpu_info` text,
	`graphics_card_info` text,
	`network_card_info` text,
	`created_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`updated_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`deleted_at` text
);

CREATE UNIQUE INDEX `device_guest_os_hardware_device_guest_os_key` ON `device_guest_os_hardware` (`device_id`,`guest_os_id`);
CREATE TABLE `device_info` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`device_id` text NOT NULL,
	`disk_size` integer,
	`disk_info` text,
	`memory_size` integer,
	`memory_info` text,
	`board_model` text,
	`board_info` text,
	`cpu_model` text,
	`cpu_info` text,
	`graphics_card_model` text,
	`graphics_card_info` text,
	`network_card_model` text,
	`network_card_info` text,
	`online_status` integer DEFAULT false NOT NULL,
	`software_version` text,
	`image_count` integer,
	`image_size` integer,
	`cloud_desktop_version` text,
	`gt_version` text,
	`gt_auth_type` integer,
	`created_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`updated_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`deleted_at` text
);

CREATE UNIQUE INDEX `device_info_device_id_unique` ON `device_info` (`device_id`);
CREATE TABLE `device_running_time` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`device_id` text NOT NULL,
	`duration` integer DEFAULT 0 NOT NULL,
	`boot_at` text NOT NULL,
	`boot_end_at` text,
	`boot_id` integer NOT NULL,
	`created_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`updated_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`deleted_at` text
);

CREATE UNIQUE INDEX `device_running_time_device_id_boot_id_key` ON `device_running_time` (`device_id`,`boot_id`);
CREATE TABLE `device_running_time_backup` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`device_id` text NOT NULL,
	`duration` integer DEFAULT 0 NOT NULL,
	`boot_at` text NOT NULL,
	`boot_end_at` text,
	`boot_id` integer NOT NULL,
	`created_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`updated_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`deleted_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL
);

CREATE TABLE `devices` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`device_id` text NOT NULL,
	`mac` text NOT NULL,
	`ip` text,
	`name` text,
	`created_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`updated_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`deleted_at` text
);

CREATE UNIQUE INDEX `devices_device_id_unique` ON `devices` (`device_id`);
CREATE UNIQUE INDEX `devices_mac_unique` ON `devices` (`mac`);
CREATE TABLE `software_catalog` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`software_name` text NOT NULL,
	`software_version` text NOT NULL,
	`icon_data` text NOT NULL,
	`software_size` integer,
	`created_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`updated_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`deleted_at` text
);

CREATE UNIQUE INDEX `software_catalog_name_version_key` ON `software_catalog` (`software_name`,`software_version`);
CREATE TABLE `software_usage` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`device_id` text NOT NULL,
	`software_name` text NOT NULL,
	`duration` integer DEFAULT 0 NOT NULL,
	`times` integer DEFAULT 0 NOT NULL,
	`version` text,
	`boot_at` text NOT NULL,
	`boot_id` integer NOT NULL,
	`created_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`updated_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`deleted_at` text
);

CREATE UNIQUE INDEX `software_usage_device_boot_software_version_key` ON `software_usage` (`device_id`,`boot_id`,`software_name`,`version`);
CREATE INDEX `software_usage_device_time_usage_idx` ON `software_usage` (`boot_at`,`deleted_at`,`software_name`,`version`);
CREATE TABLE `software_usage_backup` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`device_id` text NOT NULL,
	`software_name` text NOT NULL,
	`duration` integer DEFAULT 0 NOT NULL,
	`times` integer DEFAULT 0 NOT NULL,
	`version` text,
	`boot_at` text NOT NULL,
	`boot_id` integer NOT NULL,
	`created_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`updated_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`deleted_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL
);


ALTER TABLE `device_info` ADD `model` text;
ALTER TABLE `device_info` ADD `asset_supported` integer DEFAULT false NOT NULL;

CREATE TABLE `data_migrations` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`migration_key` text NOT NULL,
	`status` text NOT NULL,
	`detail` text
);

CREATE UNIQUE INDEX `data_migrations_migration_key_unique` ON `data_migrations` (`migration_key`);
CREATE TABLE `device_discovery_cache` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`ip` text NOT NULL,
	`mac` text NOT NULL,
	`name` text
);

CREATE UNIQUE INDEX `device_discovery_cache_mac_is_deleted_key` ON `device_discovery_cache` (`mac`,`is_deleted`);
CREATE INDEX `idx_device_discovery_cache_ip_deleted` ON `device_discovery_cache` (`ip`,`is_deleted`);
CREATE TABLE `device_group_devices` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`group_id` integer NOT NULL,
	`ip` text NOT NULL,
	`mac` text NOT NULL,
	`name` text
);

CREATE UNIQUE INDEX `device_group_devices_group_mac_is_deleted_key` ON `device_group_devices` (`group_id`,`mac`,`is_deleted`);
CREATE INDEX `idx_device_group_devices_group_deleted_mac` ON `device_group_devices` (`group_id`,`is_deleted`,`mac`);
CREATE INDEX `idx_device_group_devices_group_deleted_ip` ON `device_group_devices` (`group_id`,`is_deleted`,`ip`);
CREATE TABLE `device_group_folder_managers` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`folder_id` integer NOT NULL,
	`user_id` integer NOT NULL
);

CREATE UNIQUE INDEX `device_group_folder_managers_folder_user_is_deleted_key` ON `device_group_folder_managers` (`folder_id`,`user_id`,`is_deleted`);
CREATE INDEX `idx_device_group_folder_managers_folder_deleted_user` ON `device_group_folder_managers` (`folder_id`,`is_deleted`,`user_id`);
CREATE INDEX `idx_device_group_folder_managers_user_deleted_folder` ON `device_group_folder_managers` (`user_id`,`is_deleted`,`folder_id`);
CREATE TABLE `device_group_folders` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`folder_uid` text NOT NULL,
	`folder_name` text NOT NULL,
	`parent_id` integer,
	`order_num` integer DEFAULT 0 NOT NULL
);

CREATE UNIQUE INDEX `device_group_folders_folder_uid_unique` ON `device_group_folders` (`folder_uid`);
CREATE UNIQUE INDEX `device_group_folders_root_folder_name_is_deleted_key` ON `device_group_folders` (`folder_name`,`is_deleted`) WHERE "device_group_folders"."parent_id" is null;
CREATE UNIQUE INDEX `device_group_folders_parent_folder_name_is_deleted_key` ON `device_group_folders` (`parent_id`,`folder_name`,`is_deleted`) WHERE "device_group_folders"."parent_id" is not null;
CREATE INDEX `idx_device_group_folders_parent_deleted_order` ON `device_group_folders` (`parent_id`,`is_deleted`,`order_num`);
CREATE INDEX `idx_device_group_folders_parent_name_deleted` ON `device_group_folders` (`parent_id`,`folder_name`,`is_deleted`);
CREATE TABLE `device_group_managers` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`group_id` integer NOT NULL,
	`user_id` integer NOT NULL
);

CREATE UNIQUE INDEX `device_group_managers_group_user_is_deleted_key` ON `device_group_managers` (`group_id`,`user_id`,`is_deleted`);
CREATE INDEX `idx_device_group_managers_group_deleted_user` ON `device_group_managers` (`group_id`,`is_deleted`,`user_id`);
CREATE INDEX `idx_device_group_managers_user_deleted_group` ON `device_group_managers` (`user_id`,`is_deleted`,`group_id`);
CREATE TABLE `device_groups` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`group_uid` text NOT NULL,
	`group_name` text NOT NULL,
	`folder_id` integer,
	`order_num` integer DEFAULT 0 NOT NULL
);

CREATE UNIQUE INDEX `device_groups_group_uid_unique` ON `device_groups` (`group_uid`);
CREATE UNIQUE INDEX `device_groups_root_group_name_is_deleted_key` ON `device_groups` (`group_name`,`is_deleted`) WHERE "device_groups"."folder_id" is null;
CREATE UNIQUE INDEX `device_groups_folder_group_name_is_deleted_key` ON `device_groups` (`folder_id`,`group_name`,`is_deleted`) WHERE "device_groups"."folder_id" is not null;
CREATE INDEX `idx_device_groups_folder_deleted_order` ON `device_groups` (`folder_id`,`is_deleted`,`order_num`);
CREATE INDEX `idx_device_groups_folder_name_deleted` ON `device_groups` (`folder_id`,`group_name`,`is_deleted`);
CREATE TABLE `device_policies` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`task_id` text NOT NULL,
	`payload` text NOT NULL
);

CREATE UNIQUE INDEX `device_policies_task_id_unique` ON `device_policies` (`task_id`);
CREATE INDEX `idx_device_policies_update_deleted` ON `device_policies` (`update_time`,`is_deleted`);
CREATE TABLE `permissions` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`permission_key` text NOT NULL,
	`permission_name` text NOT NULL,
	`sort` integer DEFAULT 0 NOT NULL
);

CREATE UNIQUE INDEX `permissions_permission_key_unique` ON `permissions` (`permission_key`);
CREATE INDEX `idx_permissions_key_deleted` ON `permissions` (`permission_key`,`is_deleted`);
CREATE TABLE `role_permissions` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`role_id` integer NOT NULL,
	`permission_id` integer NOT NULL
);

CREATE UNIQUE INDEX `role_permissions_role_permission_is_deleted_key` ON `role_permissions` (`role_id`,`permission_id`,`is_deleted`);
CREATE INDEX `idx_role_permissions_role_deleted_permission` ON `role_permissions` (`role_id`,`is_deleted`,`permission_id`);
CREATE INDEX `idx_role_permissions_permission_deleted_role` ON `role_permissions` (`permission_id`,`is_deleted`,`role_id`);
CREATE TABLE `roles` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`role_id` text NOT NULL,
	`name` text NOT NULL,
	`description` text DEFAULT '' NOT NULL,
	`is_builtin` integer DEFAULT false NOT NULL
);

CREATE UNIQUE INDEX `roles_role_id_unique` ON `roles` (`role_id`);
CREATE UNIQUE INDEX `roles_name_is_deleted_key` ON `roles` (`name`,`is_deleted`);
CREATE TABLE `server_configs` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`config_key` text NOT NULL,
	`allow_web` integer DEFAULT false NOT NULL,
	`port` integer NOT NULL,
	`image_data_dir` text DEFAULT '' NOT NULL,
	`transfer_type` text DEFAULT '' NOT NULL,
	`pin_number` text DEFAULT '' NOT NULL,
	`allow_pin` integer DEFAULT false NOT NULL,
	`cloud_client_id` text DEFAULT '' NOT NULL
);

CREATE UNIQUE INDEX `server_configs_config_key_unique` ON `server_configs` (`config_key`);
CREATE TABLE `user_device_group_scopes` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`user_id` integer NOT NULL,
	`group_id` integer NOT NULL
);

CREATE UNIQUE INDEX `user_device_group_scopes_user_group_is_deleted_key` ON `user_device_group_scopes` (`user_id`,`group_id`,`is_deleted`);
CREATE INDEX `idx_user_device_group_scopes_user_deleted_group` ON `user_device_group_scopes` (`user_id`,`is_deleted`,`group_id`);
CREATE INDEX `idx_user_device_group_scopes_group_deleted_user` ON `user_device_group_scopes` (`group_id`,`is_deleted`,`user_id`);
CREATE TABLE `users` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`user_id` text NOT NULL,
	`name` text NOT NULL,
	`password` text NOT NULL,
	`display_name` text,
	`role_id` integer NOT NULL
);

CREATE UNIQUE INDEX `users_user_id_unique` ON `users` (`user_id`);
CREATE UNIQUE INDEX `users_name_is_deleted_key` ON `users` (`name`,`is_deleted`);
CREATE INDEX `idx_users_role_deleted` ON `users` (`role_id`,`is_deleted`);

CREATE TABLE `audit_logs` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`module` text NOT NULL,
	`action` text NOT NULL,
	`operator` text NOT NULL,
	`operator_id` text NOT NULL,
	`detail` text,
	`status` text NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL
);

CREATE INDEX `idx_audit_logs_create_time` ON `audit_logs` (`create_time`);
CREATE INDEX `idx_audit_logs_module` ON `audit_logs` (`module`);
CREATE INDEX `idx_audit_logs_operator` ON `audit_logs` (`operator`);

CREATE TABLE `image_edit_shares` (
  `id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
  `create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
  `update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
  `is_deleted` integer DEFAULT false NOT NULL,
  `token` text NOT NULL,
  `img_gv_id` text NOT NULL,
  `name` text NOT NULL,
  `creator_user_id` text NOT NULL,
  `expire_time` text NOT NULL
);

CREATE UNIQUE INDEX `image_edit_shares_token_key` ON `image_edit_shares` (`token`);
CREATE INDEX `idx_image_edit_shares_img_gv_id_deleted` ON `image_edit_shares` (`img_gv_id`,`is_deleted`);
CREATE INDEX `idx_image_edit_shares_expire_deleted` ON `image_edit_shares` (`expire_time`,`is_deleted`);


CREATE TABLE `upload_files` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`file_id` text NOT NULL,
	`original_name` text NOT NULL,
	`size` integer NOT NULL,
	`md5` text NOT NULL,
	`last_access_at` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL
);

CREATE UNIQUE INDEX `upload_files_file_id_key` ON `upload_files` (`file_id`);
CREATE INDEX `idx_upload_files_md5` ON `upload_files` (`md5`);
CREATE INDEX `idx_upload_files_name_size` ON `upload_files` (`original_name`,`size`);
CREATE INDEX `idx_upload_files_last_access` ON `upload_files` (`last_access_at`);

ALTER TABLE `server_configs` ADD `image_transfer_type` text DEFAULT '' NOT NULL;

CREATE TABLE `user_preferences` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`user_id` integer NOT NULL,
	`pref_key` text NOT NULL,
	`value` text NOT NULL
);

CREATE UNIQUE INDEX `user_preferences_user_key_is_deleted_key` ON `user_preferences` (`user_id`,`pref_key`,`is_deleted`);
CREATE INDEX `idx_user_preferences_user_deleted_key` ON `user_preferences` (`user_id`,`is_deleted`,`pref_key`);

CREATE INDEX `device_running_time_backup_device_boot_idx` ON `device_running_time_backup` (`device_id`,`boot_id`);
CREATE INDEX `software_usage_backup_device_boot_idx` ON `software_usage_backup` (`device_id`,`boot_id`);

CREATE TABLE `watermark_templates` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`is_deleted` integer DEFAULT false NOT NULL,
	`name` text NOT NULL,
	`config` text NOT NULL,
	`creator_user_id` text NOT NULL
);

CREATE INDEX `idx_watermark_templates_deleted_name` ON `watermark_templates` (`is_deleted`,`name`);

CREATE TABLE `device_gray_list` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`mac` text NOT NULL,
	`ip` text,
	`name` text,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL
);

CREATE UNIQUE INDEX `device_gray_list_mac_unique` ON `device_gray_list` (`mac`);

CREATE TABLE `device_info_snapshots` (
	`id` integer PRIMARY KEY AUTOINCREMENT NOT NULL,
	`mac` text NOT NULL,
	`info_snapshot` text NOT NULL,
	`create_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL,
	`update_time` text DEFAULT (STRFTIME('%Y-%m-%dT%H:%M:%fZ', 'now')) NOT NULL
);

CREATE UNIQUE INDEX `device_info_snapshots_mac_unique` ON `device_info_snapshots` (`mac`);
