SET LOCAL lock_timeout = '5s';

ALTER TABLE channels
    VALIDATE CONSTRAINT fk_channels_subsite_id;
