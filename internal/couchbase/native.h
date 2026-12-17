#pragma once
#include <stddef.h>
#include <stdint.h>

typedef struct vs_cbl_db vs_cbl_db;
typedef struct vs_cbl_reader vs_cbl_reader;
typedef struct vs_cbl_blob_writer vs_cbl_blob_writer;
typedef struct vs_cbl_blob vs_cbl_blob;

int vs_cbl_open(const char *directory, const char *name, int full_sync, vs_cbl_db **out, char *error, size_t error_cap);
int vs_cbl_close(vs_cbl_db *db, char *error, size_t error_cap);
int vs_cbl_begin(vs_cbl_db *db, char *error, size_t error_cap);
int vs_cbl_end(vs_cbl_db *db, int commit, char *error, size_t error_cap);
int vs_cbl_get_child_id(vs_cbl_db *db, const char *parent_document_id, const char *entry_document_id, const char *child_name, char **node_id, size_t *node_id_len, int *is_directory, char *error, size_t error_cap);
int vs_cbl_get_entry_id(vs_cbl_db *db, const char *entry_document_id, char **node_id, size_t *node_id_len, char *error, size_t error_cap);
int vs_cbl_get_child_node_json(vs_cbl_db *db, const char *parent_document_id, const char *entry_document_id, const char *child_name, char **node_document_id, size_t *node_document_id_len, char **json, size_t *json_len, int *is_directory, char *error, size_t error_cap);
int vs_cbl_get_legacy_child_id(vs_cbl_db *db, const char *parent_document_id, const char *child_name, char **node_id, size_t *node_id_len, int *is_directory, char *error, size_t error_cap);
int vs_cbl_list_children(vs_cbl_db *db, const char *account, const char *parent_id, char **json, size_t *json_len, char *error, size_t error_cap);
int vs_cbl_list_children_with_nodes(vs_cbl_db *db, const char *account, const char *parent_id, char **json, size_t *json_len, char *error, size_t error_cap);
int vs_cbl_list_children_join(vs_cbl_db *db, const char *account, const char *parent_id, char **json, size_t *json_len, char *error, size_t error_cap);
int vs_cbl_get_json(vs_cbl_db *db, const char *document_id, char **json, size_t *json_len, char *error, size_t error_cap);
int vs_cbl_put_json(vs_cbl_db *db, const char *document_id, const char *json, size_t json_len, char *error, size_t error_cap);
int vs_cbl_put_json_with_blobs(vs_cbl_db *db, const char *document_id, const char *json, size_t json_len, vs_cbl_blob **blobs, size_t blob_count, char *error, size_t error_cap);
int vs_cbl_delete(vs_cbl_db *db, const char *document_id, char *error, size_t error_cap);
int vs_cbl_blob_create(vs_cbl_db *db, const void *data, size_t data_len, char **json, size_t *json_len, char *error, size_t error_cap);
int vs_cbl_blob_writer_open(vs_cbl_db *db, vs_cbl_blob_writer **out, char *error, size_t error_cap);
int vs_cbl_blob_writer_write(vs_cbl_blob_writer *writer, const void *data, size_t data_len, char *error, size_t error_cap);
int vs_cbl_blob_writer_finish(vs_cbl_db *db, vs_cbl_blob_writer *writer, char **json, size_t *json_len, char *error, size_t error_cap);
int vs_cbl_blob_writer_finish_object(vs_cbl_blob_writer *writer, vs_cbl_blob **out, char *error, size_t error_cap);
vs_cbl_blob *vs_cbl_blob_retain(vs_cbl_blob *blob);
void vs_cbl_blob_release(vs_cbl_blob *blob);
void vs_cbl_blob_writer_close(vs_cbl_blob_writer *writer);
int vs_cbl_reader_open(vs_cbl_db *db, const char *document_id, vs_cbl_reader **out, char **json, size_t *json_len, char *error, size_t error_cap);
int vs_cbl_reader_read(vs_cbl_reader *reader, uint64_t chunk_index, uint64_t offset, void *dst, size_t length, char *error, size_t error_cap);
void vs_cbl_reader_close(vs_cbl_reader *reader);
void vs_cbl_free(void *ptr);
