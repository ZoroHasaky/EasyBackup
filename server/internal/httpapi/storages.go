package httpapi

import (
	"context"
	"time"

	"github.com/google/uuid"

	"easybackup/internal/storage"
)

func toStorage(s *storage.Storage, repositories int64) Storage {
	id, _ := uuid.Parse(s.ID)
	out := Storage{
		Id: id, Name: s.Name, Type: StorageType(s.Type), Summary: s.Summary(), BasePath: s.BasePath,
		Proxy: s.Proxy, TpsLimit: float32(s.TPSLimit), Repositories: int(repositories),
		SecretSet: s.Secret.SecretKey != "" || s.Secret.Password != "" || s.Secret.Rclone != "",
		CreatedAt: time.UnixMilli(s.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(s.UpdatedAt).UTC(),
	}
	c := s.Config
	switch s.Type {
	case storage.TypeS3:
		preset := S3ConfigPreset(c.Preset)
		lookup := S3ConfigBucketLookup(c.BucketLookup)
		out.S3 = &S3Config{Preset: &preset, Endpoint: &c.Endpoint, Region: &c.Region, Bucket: &c.Bucket,
			AccessKey: &c.AccessKey, BucketLookup: &lookup}
	case storage.TypeWebDAV, storage.TypeOpenList:
		vendor := WebdavConfigVendor(c.Vendor)
		out.Webdav = &WebdavConfig{Url: &c.URL, Vendor: &vendor, User: &c.User}
	case storage.TypeRclone:
		out.RcloneType = &c.RcloneType
	}
	return out
}

// fromStorageInput 把请求体转成存储。敏感字段没有传时是空串，修改时由 storage.Merge 保持原值。
func fromStorageInput(in StorageInput) *storage.Storage {
	s := &storage.Storage{
		Name: in.Name, Type: string(in.Type), BasePath: deref(in.BasePath), Proxy: deref(in.Proxy),
		TPSLimit: float64(deref(in.TpsLimit)),
		Secret:   storage.Secret{SecretKey: deref(in.SecretKey), Password: deref(in.Password), Rclone: deref(in.RcloneConfig)},
	}
	if in.S3 != nil {
		s.Config.Preset = string(deref(in.S3.Preset))
		s.Config.Endpoint = deref(in.S3.Endpoint)
		s.Config.Region = deref(in.S3.Region)
		s.Config.Bucket = deref(in.S3.Bucket)
		s.Config.AccessKey = deref(in.S3.AccessKey)
		s.Config.BucketLookup = string(deref(in.S3.BucketLookup))
	}
	if in.Webdav != nil {
		s.Config.URL = deref(in.Webdav.Url)
		s.Config.Vendor = string(deref(in.Webdav.Vendor))
		s.Config.User = deref(in.Webdav.User)
	}
	return s
}

func (s *Server) ListStorages(ctx context.Context, _ ListStoragesRequestObject) (ListStoragesResponseObject, error) {
	list, counts, err := s.storages.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make(ListStorages200JSONResponse, len(list))
	for i, st := range list {
		out[i] = toStorage(st, counts[st.ID])
	}
	return out, nil
}

func (s *Server) CreateStorage(ctx context.Context, req CreateStorageRequestObject) (CreateStorageResponseObject, error) {
	st, err := s.storages.Create(ctx, fromStorageInput(*req.Body))
	if err != nil {
		return nil, err
	}
	return CreateStorage201JSONResponse(toStorage(st, 0)), nil
}

func (s *Server) GetStorage(ctx context.Context, req GetStorageRequestObject) (GetStorageResponseObject, error) {
	st, err := s.storages.Get(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	_, counts, err := s.storages.List(ctx)
	if err != nil {
		return nil, err
	}
	return GetStorage200JSONResponse(toStorage(st, counts[st.ID])), nil
}

func (s *Server) UpdateStorage(ctx context.Context, req UpdateStorageRequestObject) (UpdateStorageResponseObject, error) {
	st, err := s.storages.Update(ctx, req.Id.String(), fromStorageInput(*req.Body))
	if err != nil {
		return nil, err
	}
	_, counts, err := s.storages.List(ctx)
	if err != nil {
		return nil, err
	}
	return UpdateStorage200JSONResponse(toStorage(st, counts[st.ID])), nil
}

func (s *Server) DeleteStorage(ctx context.Context, req DeleteStorageRequestObject) (DeleteStorageResponseObject, error) {
	if err := s.storages.Delete(ctx, req.Id.String()); err != nil {
		return nil, err
	}
	return DeleteStorage204Response{}, nil
}

func (s *Server) TestStorageInput(ctx context.Context, req TestStorageInputRequestObject) (TestStorageInputResponseObject, error) {
	b := req.Body
	in := StorageInput{
		Name: b.Name, Type: b.Type, BasePath: b.BasePath, Proxy: b.Proxy, TpsLimit: b.TpsLimit, S3: b.S3, Webdav: b.Webdav,
		SecretKey: b.SecretKey, Password: b.Password, RcloneConfig: b.RcloneConfig,
	}
	existing := ""
	if b.StorageId != nil {
		existing = b.StorageId.String()
	}
	st, err := s.storages.Prepare(ctx, fromStorageInput(in), existing)
	if err != nil {
		return nil, err
	}
	return TestStorageInput200JSONResponse(toTestResult(s.storages.Test(ctx, st))), nil
}

func (s *Server) TestStorage(ctx context.Context, req TestStorageRequestObject) (TestStorageResponseObject, error) {
	st, err := s.storages.Get(ctx, req.Id.String())
	if err != nil {
		return nil, err
	}
	return TestStorage200JSONResponse(toTestResult(s.storages.Test(ctx, st))), nil
}

func toTestResult(r storage.TestResult) TestResult {
	return TestResult{Ok: r.OK, Message: r.Message, DurationMs: r.DurationMs}
}
