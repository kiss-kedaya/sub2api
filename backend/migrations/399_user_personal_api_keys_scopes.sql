-- 为用户个人接口密钥（user_personal_api_keys）增加可选的推理 API Key 写权限开关：
--   * 默认 FALSE（最小权限原则：所有既有密钥及未显式勾选的新密钥均保持严格只读，绝不静默提权）；
--   * 仅当用户在个人资料页经严格身份校验（密码 / TOTP / Passkey）显式开启后，
--     才允许该 uak_ 调用本人 /api/v1/keys* 写接口（创建、编辑、轮换、拉黑机房 IP、删除）；
--   * 密码、2FA、通行密钥、账号绑定、封存密文、邀请提现、支付、工单、团队与分站管理面始终禁止；
--   * PostgreSQL 11+ 对 NOT NULL DEFAULT FALSE 常量列采用纯元数据变更，单表瞬间完成，
--     且显式设置 SET LOCAL lock_timeout = '5s' 防止异常长事务阻塞；对旧版本蓝绿实例完全向后兼容。
SET LOCAL lock_timeout = '5s';

ALTER TABLE user_personal_api_keys
    ADD COLUMN IF NOT EXISTS allow_api_key_write BOOLEAN NOT NULL DEFAULT FALSE;
