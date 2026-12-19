CREATE OR REPLACE FUNCTION skill_manual_default_title(manual_path text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT CASE
        WHEN package_name <> '' AND package_name <> basename
            AND octet_length(package_name || ' · ' || basename) <= 160
            THEN package_name || ' · ' || basename
        ELSE basename
    END
    FROM (
        SELECT CASE split_part(manual_path, '/', 1)
            WHEN 'h3' THEN split_part(manual_path, '/', 2)
            WHEN 'modelscope' THEN split_part(manual_path, '/', 3)
            WHEN 'library' THEN split_part(manual_path, '/', 3)
            ELSE ''
        END AS package_name,
        regexp_replace(manual_path, '^.*/', '') AS basename
    ) AS source;
$$;

-- Preserve titles that differ from the original default basename.
UPDATE skill_manual_documents
SET title = skill_manual_default_title(path)
WHERE title = regexp_replace(path, '^.*/', '')
  AND title <> skill_manual_default_title(path);
