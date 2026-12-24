-- Provider log IDs can be reused for distinct exact requests over time.
-- Request and call identities remain unique; log_id is retained as evidence only.
ALTER TABLE public.xiaoxiao_statement_confirmations
    DROP CONSTRAINT xiaoxiao_statement_confirmations_log_id_key;
