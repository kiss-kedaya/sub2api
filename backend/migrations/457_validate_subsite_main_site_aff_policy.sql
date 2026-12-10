SET LOCAL lock_timeout = '5s';

ALTER TABLE subsites
    VALIDATE CONSTRAINT chk_subsites_main_site_aff_policy;
