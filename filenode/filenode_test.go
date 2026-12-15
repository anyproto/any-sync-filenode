package filenode

import (
	"context"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/anyproto/any-sync/acl"
	"github.com/anyproto/any-sync/acl/mock_acl"
	"github.com/anyproto/any-sync/app"
	"github.com/anyproto/any-sync/auth"
	"github.com/anyproto/any-sync/auth/authproto"
	"github.com/anyproto/any-sync/auth/mock_auth"
	"github.com/anyproto/any-sync/commonfile/fileblockstore"
	"github.com/anyproto/any-sync/commonfile/fileproto"
	"github.com/anyproto/any-sync/commonfile/fileproto/fileprotoerr"
	"github.com/anyproto/any-sync/commonspace/object/acl/list"
	"github.com/anyproto/any-sync/metric"
	"github.com/anyproto/any-sync/net/peer"
	"github.com/anyproto/any-sync/net/rpc"
	"github.com/anyproto/any-sync/net/rpc/encoding"
	"github.com/anyproto/any-sync/net/rpc/rpcerr"
	"github.com/anyproto/any-sync/net/rpc/server"
	"github.com/anyproto/any-sync/nodeconf"
	"github.com/anyproto/any-sync/nodeconf/mock_nodeconf"
	"github.com/anyproto/any-sync/util/crypto"
	blocks "github.com/ipfs/go-block-format"
	"github.com/ipfs/go-cid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"storj.io/drpc"
	"storj.io/drpc/drpcconn"

	"github.com/anyproto/any-sync-filenode/config"
	"github.com/anyproto/any-sync-filenode/index"
	"github.com/anyproto/any-sync-filenode/index/mock_index"
	"github.com/anyproto/any-sync-filenode/store/mock_store"
	"github.com/anyproto/any-sync-filenode/testutil"
)

func TestFileNode_Add(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		var (
			_, storeKey = newRandKey()
			fileId      = testutil.NewRandCid().String()
			b           = testutil.NewRandBlock(1024)
		)

		aclList := defaultAclList(t, storeKey.SpaceId)
		idRaw, _ := aclList.AclState().Identity().Marshall()
		storeKey.GroupId = aclList.AclState().Identity().Account()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		fx.aclService.EXPECT().ReadList(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, spaceId string, fn func(aclList list.AclList) error) error {
				return fn(aclList)
			})

		fx.index.EXPECT().CheckLimits(ctx, storeKey)
		fx.index.EXPECT().Migrate(ctx, storeKey)
		fx.index.EXPECT().CheckAndMoveOwnership(ctx, storeKey, storeKey.GroupId, gomock.Any()).Return(nil)
		fx.index.EXPECT().BlocksLock(ctx, []blocks.Block{b}).Return(func() {}, nil)
		fx.index.EXPECT().BlocksGetNonExistent(ctx, []blocks.Block{b}).Return([]blocks.Block{b}, nil)
		fx.store.EXPECT().Add(ctx, []blocks.Block{b})
		fx.index.EXPECT().BlocksAdd(ctx, []blocks.Block{b})
		fx.index.EXPECT().CidEntriesByBlocks(ctx, []blocks.Block{b}).Return(&index.CidEntries{}, nil)
		fx.index.EXPECT().FileBind(ctx, storeKey, fileId, gomock.Any())
		fx.index.EXPECT().OnBlockUploaded(ctx, []blocks.Block{b})

		resp, err := fx.handler.BlockPush(ctx, &fileproto.BlockPushRequest{
			SpaceId: storeKey.SpaceId,
			FileId:  fileId,
			Cid:     b.Cid().Bytes(),
			Data:    b.RawData(),
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	t.Run("limit exceed", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		var (
			_, storeKey = newRandKey()
			fileId      = testutil.NewRandCid().String()
			b           = testutil.NewRandBlock(1024)
		)

		aclList := defaultAclList(t, storeKey.SpaceId)
		idRaw, _ := aclList.AclState().Identity().Marshall()
		storeKey.GroupId = aclList.AclState().Identity().Account()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		fx.aclService.EXPECT().ReadList(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, spaceId string, fn func(list.AclList) error) error {
				return fn(aclList)
			})

		fx.index.EXPECT().Migrate(ctx, storeKey)
		fx.index.EXPECT().CheckAndMoveOwnership(ctx, storeKey, storeKey.GroupId, gomock.Any()).Return(nil)
		fx.index.EXPECT().CheckLimits(ctx, storeKey).Return(index.ErrLimitExceed)

		resp, err := fx.handler.BlockPush(ctx, &fileproto.BlockPushRequest{
			SpaceId: storeKey.SpaceId,
			FileId:  fileId,
			Cid:     b.Cid().Bytes(),
			Data:    b.RawData(),
		})
		require.EqualError(t, err, fileprotoerr.ErrSpaceLimitExceeded.Error())
		require.Nil(t, resp)
	})
	t.Run("invalid cid", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		var (
			ctx, storeKey = newRandKey()
			fileId        = testutil.NewRandCid().String()
			b             = testutil.NewRandBlock(1024)
			b2            = testutil.NewRandBlock(10)
		)

		resp, err := fx.handler.BlockPush(ctx, &fileproto.BlockPushRequest{
			SpaceId: storeKey.SpaceId,
			FileId:  fileId,
			Cid:     b2.Cid().Bytes(),
			Data:    b.RawData(),
		})
		require.EqualError(t, err, ErrWrongHash.Error())
		assert.Nil(t, resp)
	})
	t.Run("err data too bif", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		var (
			ctx, key = newRandKey()
			spaceId  = key.SpaceId
			fileId   = testutil.NewRandCid().String()
			b        = testutil.NewRandBlock(cidSizeLimit + 1)
		)

		resp, err := fx.handler.BlockPush(ctx, &fileproto.BlockPushRequest{
			SpaceId: spaceId,
			FileId:  fileId,
			Cid:     b.Cid().Bytes(),
			Data:    b.RawData(),
		})
		require.EqualError(t, err, fileprotoerr.ErrQuerySizeExceeded.Error())
		assert.Nil(t, resp)
	})
	t.Run("no bind", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		var (
			networkPeerId = "networkPeerId"
			ctx           = peer.CtxWithPeerId(context.Background(), networkPeerId)
			b             = testutil.NewRandBlock(1024)
		)

		fx.nodeConf.EXPECT().NodeTypes(networkPeerId).Return([]nodeconf.NodeType{nodeconf.NodeTypeCoordinator})
		fx.index.EXPECT().BlocksLock(ctx, []blocks.Block{b}).Return(func() {}, nil)
		fx.store.EXPECT().Add(ctx, []blocks.Block{b})
		fx.index.EXPECT().BlocksAdd(ctx, []blocks.Block{b})
		resp, err := fx.handler.BlockPush(ctx, &fileproto.BlockPushRequest{
			Cid:  b.Cid().Bytes(),
			Data: b.RawData(),
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})
}

func TestFileNode_BlockPushMany(t *testing.T) {
	t.Run("err single block too big", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		var (
			ctx, key = newRandKey()
			fileId   = testutil.NewRandCid().String()
			b        = testutil.NewRandBlock(cidSizeLimit + 1)
		)

		resp, err := fx.handler.BlockPushMany(ctx, &fileproto.BlockPushManyRequest{
			FileBlocks: []*fileproto.FileBlocks{
				{
					SpaceId: key.SpaceId,
					FileId:  fileId,
					Blocks: []*fileproto.Block{
						{Cid: b.Cid().Bytes(), Data: b.RawData()},
					},
				},
			},
		})
		require.EqualError(t, err, fileprotoerr.ErrQuerySizeExceeded.Error())
		assert.Nil(t, resp)
	})
}

func TestFileNode_Get(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		ctx, key := newRandKey()
		spaceId := key.SpaceId
		b := testutil.NewRandBlock(10)
		fx.index.EXPECT().CidExists(gomock.Any(), b.Cid()).Return(true, nil)
		fx.store.EXPECT().Get(ctx, b.Cid()).Return(b, nil)
		resp, err := fx.handler.BlockGet(ctx, &fileproto.BlockGetRequest{
			SpaceId: spaceId,
			Cid:     b.Cid().Bytes(),
		})
		require.NoError(t, err)
		assert.Equal(t, b.RawData(), resp.Data)
	})
	t.Run("not found", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		ctx, key := newRandKey()
		spaceId := key.SpaceId
		b := testutil.NewRandBlock(10)
		fx.index.EXPECT().CidExists(gomock.Any(), b.Cid()).Return(false, nil)
		resp, err := fx.handler.BlockGet(ctx, &fileproto.BlockGetRequest{
			SpaceId: spaceId,
			Cid:     b.Cid().Bytes(),
		})
		require.EqualError(t, err, fileblockstore.ErrCIDNotFound.Error())
		assert.Nil(t, resp)
	})
}

func TestFileNode_Check(t *testing.T) {
	fx := newFixture(t)
	defer fx.Finish(t)
	var _, storeKey = newRandKey()
	var bs = testutil.NewRandBlocks(3)
	cids := make([][]byte, len(bs))
	for _, b := range bs {
		cids = append(cids, b.Cid().Bytes())
	}

	aclList := defaultAclList(t, storeKey.SpaceId)
	idRaw, _ := aclList.AclState().Identity().Marshall()
	storeKey.GroupId = aclList.AclState().Identity().Account()
	ctx := peer.CtxWithIdentity(context.Background(), idRaw)

	fx.aclService.EXPECT().ReadList(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, spaceId string, fn func(list.AclList) error) error {
			return fn(aclList)
		})

	fx.index.EXPECT().Migrate(ctx, storeKey)
	fx.index.EXPECT().CheckAndMoveOwnership(ctx, storeKey, storeKey.GroupId, gomock.Any()).Return(nil)
	fx.index.EXPECT().CidExistsInSpace(ctx, storeKey, testutil.BlocksToKeys(bs)).Return(testutil.BlocksToKeys(bs[:1]), nil)
	fx.index.EXPECT().CidExists(ctx, bs[1].Cid()).Return(true, nil)
	fx.index.EXPECT().CidExists(ctx, bs[2].Cid()).Return(false, nil)
	resp, err := fx.handler.BlocksCheck(ctx, &fileproto.BlocksCheckRequest{
		SpaceId: storeKey.SpaceId,
		Cids:    cids,
	})
	require.NoError(t, err)
	require.Len(t, resp.BlocksAvailability, len(bs))
	assert.Equal(t, fileproto.AvailabilityStatus_ExistsInSpace, resp.BlocksAvailability[0].Status)
	assert.Equal(t, fileproto.AvailabilityStatus_Exists, resp.BlocksAvailability[1].Status)
	assert.Equal(t, fileproto.AvailabilityStatus_NotExists, resp.BlocksAvailability[2].Status)
}

func TestFileNode_BlocksBind(t *testing.T) {
	fx := newFixture(t)
	defer fx.Finish(t)
	var (
		_, storeKey = newRandKey()
		fileId      = testutil.NewRandCid().String()
		bs          = testutil.NewRandBlocks(3)
		cidsB       = make([][]byte, len(bs))
		cids        = make([]cid.Cid, len(bs))
		cidEntries  = &index.CidEntries{}
	)
	for i, b := range bs {
		cids[i] = b.Cid()
		cidsB[i] = b.Cid().Bytes()
	}

	aclList := defaultAclList(t, storeKey.SpaceId)
	idRaw, _ := aclList.AclState().Identity().Marshall()
	storeKey.GroupId = aclList.AclState().Identity().Account()
	ctx := peer.CtxWithIdentity(context.Background(), idRaw)

	fx.aclService.EXPECT().ReadList(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, spaceId string, fn func(list.AclList) error) error {
			return fn(aclList)
		})

	fx.index.EXPECT().CheckLimits(ctx, storeKey)
	fx.index.EXPECT().Migrate(ctx, storeKey)
	fx.index.EXPECT().CheckAndMoveOwnership(ctx, storeKey, storeKey.GroupId, gomock.Any()).Return(nil)
	fx.index.EXPECT().CidEntries(ctx, cids).Return(cidEntries, nil)
	fx.index.EXPECT().FileBind(ctx, storeKey, fileId, cidEntries)

	resp, err := fx.handler.BlocksBind(ctx, &fileproto.BlocksBindRequest{
		SpaceId: storeKey.SpaceId,
		FileId:  fileId,
		Cids:    cidsB,
	})
	require.NotNil(t, resp)
	require.NoError(t, err)

}

func TestFileNode_FileInfo(t *testing.T) {
	fx := newFixture(t)
	defer fx.Finish(t)

	var (
		_, storeKey = newRandKey()
		fileId1     = testutil.NewRandCid().String()
		fileId2     = testutil.NewRandCid().String()
	)

	aclList := defaultAclList(t, storeKey.SpaceId)
	idRaw, _ := aclList.AclState().Identity().Marshall()
	storeKey.GroupId = aclList.AclState().Identity().Account()
	ctx := peer.CtxWithIdentity(context.Background(), idRaw)

	fx.aclService.EXPECT().ReadList(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, spaceId string, fn func(list.AclList) error) error {
			return fn(aclList)
		})

	fx.index.EXPECT().Migrate(ctx, storeKey)
	fx.index.EXPECT().CheckAndMoveOwnership(ctx, storeKey, storeKey.GroupId, gomock.Any()).Return(nil)
	fx.index.EXPECT().FileInfo(ctx, storeKey, fileId1, fileId2).Return([]index.FileInfo{{1, 1}, {2, 2}}, nil)

	resp, err := fx.handler.FilesInfo(ctx, &fileproto.FilesInfoRequest{
		SpaceId: storeKey.SpaceId,
		FileIds: []string{fileId1, fileId2},
	})
	require.NoError(t, err)
	require.Len(t, resp.FilesInfo, 2)
	assert.Equal(t, uint64(1), resp.FilesInfo[0].UsageBytes)
	assert.Equal(t, uint64(2), resp.FilesInfo[1].UsageBytes)
}

func TestFileNode_AccountInfo(t *testing.T) {
	fx := newFixture(t)
	defer fx.Finish(t)

	var (
		ctx, storeKey = newRandKey()
		secondSpaceId = testutil.NewRandSpaceId()
	)
	fx.index.EXPECT().GroupInfo(ctx, storeKey.GroupId).Return(index.GroupInfo{
		BytesUsage:   100,
		CidsCount:    10,
		SpaceIds:     []string{storeKey.SpaceId, secondSpaceId},
		Limit:        90000,
		AccountLimit: 100000,
	}, nil)
	fx.index.EXPECT().SpaceInfo(ctx, storeKey).Return(index.SpaceInfo{
		BytesUsage: 90,
		CidsCount:  9,
		FileCount:  1,
	}, nil)
	fx.index.EXPECT().SpaceInfo(ctx, index.Key{GroupId: storeKey.GroupId, SpaceId: secondSpaceId}).Return(index.SpaceInfo{
		BytesUsage: 80,
		CidsCount:  8,
		FileCount:  2,
		Limit:      100,
	}, nil)

	resp, err := fx.handler.AccountInfo(ctx, &fileproto.AccountInfoRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Spaces, 2)
	assert.Equal(t, uint64(100), resp.TotalUsageBytes)
	assert.Equal(t, uint64(10), resp.TotalCidsCount)
	assert.Equal(t, uint64(90000), resp.LimitBytes)
	assert.Equal(t, uint64(100000), resp.AccountLimitBytes)

	assert.Equal(t, uint64(90), resp.Spaces[0].SpaceUsageBytes)
	assert.Equal(t, uint64(9), resp.Spaces[0].CidsCount)
	assert.Equal(t, uint64(1), resp.Spaces[0].FilesCount)
	assert.Equal(t, uint64(90000), resp.Spaces[0].LimitBytes)
	assert.Equal(t, uint64(100), resp.Spaces[0].TotalUsageBytes)

	assert.Equal(t, uint64(80), resp.Spaces[1].SpaceUsageBytes)
	assert.Equal(t, uint64(8), resp.Spaces[1].CidsCount)
	assert.Equal(t, uint64(2), resp.Spaces[1].FilesCount)
	assert.Equal(t, uint64(100), resp.Spaces[1].LimitBytes)
	assert.Equal(t, uint64(80), resp.Spaces[1].TotalUsageBytes)
}

func TestFileNode_SpaceInfo(t *testing.T) {
	t.Run("basic test", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)

		var (
			_, storeKey = newRandKey()
		)

		aclList := defaultAclList(t, storeKey.SpaceId)
		idRaw, _ := aclList.AclState().Identity().Marshall()
		storeKey.GroupId = aclList.AclState().Identity().Account()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		fx.aclService.EXPECT().ReadList(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, spaceId string, fn func(list.AclList) error) error {
				return fn(aclList)
			})

		fx.index.EXPECT().Migrate(ctx, storeKey)
		fx.index.EXPECT().CheckAndMoveOwnership(ctx, storeKey, storeKey.GroupId, gomock.Any()).Return(nil)

		fx.index.EXPECT().GroupInfo(ctx, storeKey.GroupId).Return(index.GroupInfo{
			BytesUsage:   100,
			CidsCount:    10,
			SpaceIds:     []string{storeKey.SpaceId},
			Limit:        90000,
			AccountLimit: 100000,
		}, nil)
		fx.index.EXPECT().SpaceInfo(ctx, storeKey).Return(index.SpaceInfo{
			BytesUsage: 90,
			CidsCount:  9,
			FileCount:  1,
		}, nil)

		info, err := fx.SpaceInfo(ctx, storeKey.SpaceId)
		require.NoError(t, err)
		require.NotNil(t, info)
		assert.Equal(t, uint64(90), info.SpaceUsageBytes)
		assert.Equal(t, uint64(9), info.CidsCount)
		assert.Equal(t, uint64(1), info.FilesCount)
		assert.Equal(t, uint64(90000), info.LimitBytes)
		assert.Equal(t, uint64(100), info.TotalUsageBytes)

	})

	t.Run("onetoone space info removes #1, #0", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)

		var (
			_, storeKey = newRandKey()
		)
		storeKey.SpaceId = fmt.Sprintf("%s#1", storeKey.SpaceId)
		aclList := defaultAclList(t, storeKey.SpaceId)
		idRaw, _ := aclList.AclState().Identity().Marshall()
		storeKey.GroupId = aclList.AclState().Identity().Account()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		fx.aclService.EXPECT().ReadList(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, spaceId string, fn func(list.AclList) error) error {
				return fn(aclList)
			})

		fx.index.EXPECT().Migrate(ctx, storeKey)
		fx.index.EXPECT().CheckAndMoveOwnership(ctx, storeKey, storeKey.GroupId, gomock.Any()).Return(nil)

		fx.index.EXPECT().GroupInfo(ctx, storeKey.GroupId).Return(index.GroupInfo{
			BytesUsage:   100,
			CidsCount:    10,
			SpaceIds:     []string{storeKey.SpaceId},
			Limit:        90000,
			AccountLimit: 100000,
		}, nil)
		fx.index.EXPECT().SpaceInfo(ctx, storeKey).Return(index.SpaceInfo{
			BytesUsage: 90,
			CidsCount:  9,
			FileCount:  1,
		}, nil)

		info, err := fx.SpaceInfo(ctx, storeKey.SpaceId)
		require.NoError(t, err)
		require.NotNil(t, info)
		assert.Equal(t, uint64(90), info.SpaceUsageBytes)
		assert.Equal(t, uint64(9), info.CidsCount)
		assert.Equal(t, uint64(1), info.FilesCount)
		assert.Equal(t, uint64(90000), info.LimitBytes)
		assert.Equal(t, uint64(100), info.TotalUsageBytes)
	})
}

func TestFileNode_StoreKey(t *testing.T) {
	t.Run("basic test", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)

		spaceId := "spaceId"
		aclList := defaultAclList(t, spaceId)
		idRaw, _ := aclList.AclState().Identity().Marshall()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		expectedStoreKey := index.Key{
			GroupId: aclList.AclState().Identity().Account(),
			SpaceId: "spaceId",
		}

		fx.index.EXPECT().Migrate(ctx, expectedStoreKey)
		fx.index.EXPECT().CheckAndMoveOwnership(ctx, expectedStoreKey, expectedStoreKey.GroupId, gomock.Any()).Return(nil)
		fx.index.EXPECT().CheckLimits(ctx, expectedStoreKey)
		fx.aclService.EXPECT().ReadList(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, spaceId string, fn func(list.AclList) error) error {
				return fn(aclList)
			})

		actualStoreKey, err := fx.StoreKey(ctx, "spaceId", true)
		require.NoError(t, err)
		assert.Equal(t, expectedStoreKey.GroupId, actualStoreKey.GroupId)
		assert.Equal(t, expectedStoreKey.SpaceId, actualStoreKey.SpaceId)

	})

	t.Run("oneToOne storeKey has suffixed spaceId", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)

		// make 1-1 aclState and pass identity with ctx.
		// we can't do the other way around because acl state
		// checks permissions using Storage() fn, and acl test suit executor can't parse
		// such commands with stringified binaries instead of names
		spaceId := "spaceId"
		aclList := oneToOneAclList(t, spaceId)
		idRaw, _ := aclList.AclState().Identity().Marshall()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		// make suffix via oneToOneSpaceId to avoid test flakiness:
		// acltestsuite uses random to generate accounts.
		// oneToOneSpaceId is tested separately.
		statePubKeys, err := oneToOneParticipantPubKeys(aclList.AclState().CurrentAccounts())
		require.NoError(t, err)
		expectedSuffix, err := oneToOneSpaceId(aclList.AclState().Identity().Storage(), statePubKeys, spaceId)
		require.NoError(t, err)

		expectedStoreKey := index.Key{
			GroupId: aclList.AclState().Identity().Account(),
			SpaceId: expectedSuffix,
		}

		fx.index.EXPECT().CheckLimits(ctx, expectedStoreKey)
		fx.aclService.EXPECT().ReadList(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, spaceId string, fn func(list.AclList) error) error {
				return fn(aclList)
			})

		actualStoreKey, err := fx.StoreKey(ctx, "spaceId", true)
		require.NoError(t, err)
		assert.Equal(t, expectedStoreKey.GroupId, actualStoreKey.GroupId)
		assert.Equal(t, expectedStoreKey.SpaceId, actualStoreKey.SpaceId)
	})

	t.Run("identity not a 1-1 participant but space is 1-1", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)

		spaceId := "spaceId"
		aclList := oneToOneAclList(t, spaceId)
		ctx, _ := newRandKey()

		fx.aclService.EXPECT().ReadList(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, spaceId string, fn func(list.AclList) error) error {
				return fn(aclList)
			})

		_, err := fx.StoreKey(ctx, "spaceId", true)
		require.Error(t, err)

	})

	t.Run("spaceId is empty", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)

		_, err := fx.StoreKey(context.Background(), "", true)
		require.Error(t, err)
	})
}

func TestFileNode_AccountLimitSet(t *testing.T) {
	fx := newFixture(t)
	defer fx.Finish(t)

	var peerId = "peerId"

	fx.nodeConf.EXPECT().NodeTypes(peerId).Return([]nodeconf.NodeType{nodeconf.NodeTypeCoordinator})

	ctx := peer.CtxWithPeerId(context.Background(), peerId)

	_, storeKey := newRandKey()
	identity := storeKey.GroupId

	fx.index.EXPECT().SetGroupLimit(ctx, identity, uint64(12345))

	require.NoError(t, fx.AccountLimitSet(ctx, identity, 12345))
}

func TestFileNode_SpaceLimitSet(t *testing.T) {
	fx := newFixture(t)
	defer fx.Finish(t)

	_, storeKey := newRandKey()

	aclList := defaultAclList(t, storeKey.SpaceId)
	idRaw, _ := aclList.AclState().Identity().Marshall()
	storeKey.GroupId = aclList.AclState().Identity().Account()
	ctx := peer.CtxWithIdentity(context.Background(), idRaw)

	fx.aclService.EXPECT().ReadList(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, spaceId string, fn func(list.AclList) error) error {
			return fn(aclList)
		})

	fx.index.EXPECT().Migrate(ctx, storeKey)
	fx.index.EXPECT().CheckAndMoveOwnership(ctx, storeKey, storeKey.GroupId, gomock.Any()).Return(nil)
	fx.index.EXPECT().SetSpaceLimit(ctx, storeKey, uint64(12345))
	require.NoError(t, fx.SpaceLimitSet(ctx, storeKey.SpaceId, 12345))
}

func TestFileNode_BlockDeleteUnbound(t *testing.T) {
	var peerId = "peerId"

	t.Run("success", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		c := testutil.NewRandCid()
		ctx := peer.CtxWithPeerId(context.Background(), peerId)

		fx.nodeConf.EXPECT().NodeTypes(peerId).Return([]nodeconf.NodeType{nodeconf.NodeTypeCoordinator})
		fx.index.EXPECT().DeleteUnboundCid(ctx, c).Return(true, nil)

		resp, err := fx.handler.BlockDeleteUnbound(ctx, &fileproto.BlockDeleteUnboundRequest{Cid: c.Bytes()})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	t.Run("non-existent cid is ok", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		c := testutil.NewRandCid()
		ctx := peer.CtxWithPeerId(context.Background(), peerId)

		fx.nodeConf.EXPECT().NodeTypes(peerId).Return([]nodeconf.NodeType{nodeconf.NodeTypeCoordinator})
		fx.index.EXPECT().DeleteUnboundCid(ctx, c).Return(false, nil)

		_, err := fx.handler.BlockDeleteUnbound(ctx, &fileproto.BlockDeleteUnboundRequest{Cid: c.Bytes()})
		require.NoError(t, err)
	})

	t.Run("bound cid forbidden", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		c := testutil.NewRandCid()
		ctx := peer.CtxWithPeerId(context.Background(), peerId)

		fx.nodeConf.EXPECT().NodeTypes(peerId).Return([]nodeconf.NodeType{nodeconf.NodeTypeCoordinator})
		fx.index.EXPECT().DeleteUnboundCid(ctx, c).Return(false, index.ErrCidIsBound)

		_, err := fx.handler.BlockDeleteUnbound(ctx, &fileproto.BlockDeleteUnboundRequest{Cid: c.Bytes()})
		require.ErrorIs(t, err, fileprotoerr.ErrForbidden)
	})

	t.Run("non-coordinator peer forbidden", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		c := testutil.NewRandCid()
		ctx := peer.CtxWithPeerId(context.Background(), peerId)

		fx.nodeConf.EXPECT().NodeTypes(peerId).Return([]nodeconf.NodeType{nodeconf.NodeTypeFile})

		_, err := fx.handler.BlockDeleteUnbound(ctx, &fileproto.BlockDeleteUnboundRequest{Cid: c.Bytes()})
		require.ErrorIs(t, err, fileprotoerr.ErrForbidden)
	})

	t.Run("no peer id forbidden", func(t *testing.T) {
		fx := newFixture(t)
		defer fx.Finish(t)
		c := testutil.NewRandCid()

		_, err := fx.handler.BlockDeleteUnbound(context.Background(), &fileproto.BlockDeleteUnboundRequest{Cid: c.Bytes()})
		require.ErrorIs(t, err, fileprotoerr.ErrForbidden)
	})
}

func newAclList(t *testing.T, spaceId string, initCmd string) list.AclList {
	a := list.NewAclExecutor(spaceId)
	cmds := []string{
		initCmd,
	}
	for _, cmd := range cmds {
		err := a.Execute(cmd)
		require.NoError(t, err)
	}
	return a.ActualAccounts()["a"].Acl
}

func oneToOneAclList(t *testing.T, spaceId string) list.AclList {
	return newAclList(t, spaceId, "a;b.init-onetoone::a;b")
}
func defaultAclList(t *testing.T, spaceId string) list.AclList {
	return newAclList(t, spaceId, "a.init::a")
}

type requestLogEntry struct {
	fields map[string]any
	rpc    string
}

type recordingMetric struct {
	metric.Metric
	entries []requestLogEntry
	mu      sync.Mutex
}

func (m *recordingMetric) RequestLog(ctx context.Context, rpc string, fields ...zap.Field) {
	enc := zapcore.NewMapObjectEncoder()
	for _, f := range fields {
		f.AddTo(enc)
	}
	m.mu.Lock()
	m.entries = append(m.entries, requestLogEntry{
		rpc:    rpc,
		fields: enc.Fields,
	})
	m.mu.Unlock()
	m.Metric.RequestLog(ctx, rpc, fields...)
}

func (m *recordingMetric) lastEntry() (requestLogEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.entries) == 0 {
		return requestLogEntry{}, false
	}
	return m.entries[len(m.entries)-1], true
}

type fixture struct {
	*fileNode
	metric     *recordingMetric
	auth       *mock_auth.MockAuthService
	index      *mock_index.MockIndex
	store      *mock_store.MockStore
	ctrl       *gomock.Controller
	a          *app.App
	aclService *mock_acl.MockAclService
	serv       server.DRPCServer
	nodeConf   *mock_nodeconf.MockService
}

func (fx *fixture) Finish(t *testing.T) {
	fx.ctrl.Finish()
	require.NoError(t, fx.a.Close(context.Background()))
}

func (fx *fixture) expectAddSingleBlock(ctx context.Context, p addBlockExpectation) {
	fx.aclService.EXPECT().ReadList(gomock.Any(), p.storeKey.SpaceId, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, fn func(list.AclList) error) error {
			return fn(p.aclList)
		})
	fx.index.EXPECT().Migrate(ctx, p.storeKey)
	fx.index.EXPECT().CheckAndMoveOwnership(ctx, p.storeKey, p.storeKey.GroupId, gomock.Any()).Return(nil)
	fx.index.EXPECT().CheckLimits(ctx, p.storeKey)
	fx.index.EXPECT().BlocksLock(ctx, []blocks.Block{p.block}).Return(func() {}, nil)
	fx.index.EXPECT().BlocksGetNonExistent(ctx, []blocks.Block{p.block}).Return([]blocks.Block{p.block}, nil)
	fx.store.EXPECT().Add(ctx, []blocks.Block{p.block})
	fx.index.EXPECT().BlocksAdd(ctx, []blocks.Block{p.block})
	fx.index.EXPECT().OnBlockUploaded(ctx, []blocks.Block{p.block})
	fx.index.EXPECT().CidEntriesByBlocks(ctx, []blocks.Block{p.block}).Return(&index.CidEntries{}, nil)
	fx.index.EXPECT().FileBind(ctx, p.storeKey, p.fileId, gomock.Any())
}

type addBlockExpectation struct {
	aclList  list.AclList
	block    blocks.Block
	storeKey index.Key
	fileId   string
}

func newFixture(t *testing.T) *fixture {
	return newFixtureWithAuth(t, true)
}

func newFixtureWithAuth(t *testing.T, allowAll bool) *fixture {
	ctrl := gomock.NewController(t)
	fx := &fixture{
		fileNode:   New().(*fileNode),
		metric:     &recordingMetric{Metric: metric.New()},
		auth:       mock_auth.NewMockAuthService(ctrl),
		index:      mock_index.NewMockIndex(ctrl),
		store:      mock_store.NewMockStore(ctrl),
		aclService: mock_acl.NewMockAclService(ctrl),
		nodeConf:   mock_nodeconf.NewMockService(ctrl),
		serv:       server.New(),
		ctrl:       ctrl,
		a:          new(app.App),
	}

	fx.auth.EXPECT().Name().Return(auth.CName).AnyTimes()
	fx.auth.EXPECT().Init(gomock.Any()).AnyTimes()
	fx.auth.EXPECT().Run(gomock.Any()).AnyTimes()
	fx.auth.EXPECT().Close(gomock.Any()).AnyTimes()
	if allowAll {
		fx.auth.EXPECT().IsAllow(gomock.Any(), gomock.Any()).Return(true).AnyTimes()
	}

	fx.index.EXPECT().Name().Return(index.CName).AnyTimes()
	fx.index.EXPECT().Init(gomock.Any()).AnyTimes()
	fx.index.EXPECT().Run(gomock.Any()).AnyTimes()
	fx.index.EXPECT().Close(gomock.Any()).AnyTimes()

	fx.store.EXPECT().Name().Return(fileblockstore.CName).AnyTimes()
	fx.store.EXPECT().Init(gomock.Any()).AnyTimes()

	fx.aclService.EXPECT().Name().Return(acl.CName).AnyTimes()
	fx.aclService.EXPECT().Init(gomock.Any()).AnyTimes()
	fx.aclService.EXPECT().Run(gomock.Any()).AnyTimes()
	fx.aclService.EXPECT().Close(gomock.Any()).AnyTimes()

	fx.nodeConf.EXPECT().Name().Return(nodeconf.CName).AnyTimes()
	fx.nodeConf.EXPECT().Init(gomock.Any()).AnyTimes()
	fx.nodeConf.EXPECT().Run(gomock.Any()).AnyTimes()
	fx.nodeConf.EXPECT().Close(gomock.Any()).AnyTimes()

	fx.a.Register(fx.metric).
		Register(fx.serv).
		Register(fx.auth).
		Register(fx.index).
		Register(fx.store).
		Register(fx.aclService).
		Register(fx.fileNode).
		Register(fx.nodeConf).
		Register(&config.Config{})
	require.NoError(t, fx.a.Start(context.Background()))
	return fx
}

func newRandKey() (context.Context, index.Key) {
	_, pubKey, _ := crypto.GenerateRandomEd25519KeyPair()
	pubKeyRaw, _ := pubKey.Marshall()
	return peer.CtxWithIdentity(context.Background(), pubKeyRaw), index.Key{
		SpaceId: testutil.NewRandSpaceId(),
		GroupId: pubKey.Account(),
	}
}

func mustPubKey(ctx context.Context) crypto.PubKey {
	pubKey, err := peer.CtxPubKey(ctx)
	if err != nil {
		panic(err)
	}
	return pubKey
}

type testFilesGetStream struct {
	drpc.Stream
	ctx     context.Context
	fileIds []string
}

func (s *testFilesGetStream) Context() context.Context {
	return s.ctx
}

func (s *testFilesGetStream) Send(resp *fileproto.FilesGetResponse) error {
	s.fileIds = append(s.fileIds, resp.FileId)
	return nil
}

func TestFileNode_SyncGrants(t *testing.T) {
	t.Run("blockPush denied before cid cast", func(t *testing.T) {
		fx := newFixtureWithAuth(t, false)
		defer fx.Finish(t)

		ctx, storeKey := newRandKey()
		fx.auth.EXPECT().IsAllow(ctx, auth.Action{
			SpaceId: storeKey.SpaceId,
			Op:      "blockPush",
			Perm:    authproto.Permission_FileWrite,
		}).Return(false)

		resp, err := fx.handler.BlockPush(ctx, &fileproto.BlockPushRequest{
			SpaceId: storeKey.SpaceId,
			FileId:  "file-1",
			Cid:     []byte("not-a-cid"),
			Data:    []byte("payload"),
		})
		require.ErrorIs(t, err, auth.ErrGrantRequired)
		assert.True(t, auth.IsGrantDenied(err))
		assert.Nil(t, resp)
	})

	t.Run("blockPush allowed", func(t *testing.T) {
		fx := newFixtureWithAuth(t, false)
		defer fx.Finish(t)

		_, storeKey := newRandKey()
		fileId := testutil.NewRandCid().String()
		b := testutil.NewRandBlock(256)

		aclList := defaultAclList(t, storeKey.SpaceId)
		idRaw, err := aclList.AclState().Identity().Marshall()
		require.NoError(t, err)
		storeKey.GroupId = aclList.AclState().Identity().Account()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		fx.auth.EXPECT().IsAllow(ctx, auth.Action{
			SpaceId: storeKey.SpaceId,
			Op:      "blockPush",
			Perm:    authproto.Permission_FileWrite,
		}).Return(true)
		fx.expectAddSingleBlock(ctx, addBlockExpectation{
			storeKey: storeKey,
			aclList:  aclList,
			fileId:   fileId,
			block:    b,
		})

		resp, err := fx.handler.BlockPush(ctx, &fileproto.BlockPushRequest{
			SpaceId: storeKey.SpaceId,
			FileId:  fileId,
			Cid:     b.Cid().Bytes(),
			Data:    b.RawData(),
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	t.Run("blockPushMany deduplicates single space", func(t *testing.T) {
		fx := newFixtureWithAuth(t, false)
		defer fx.Finish(t)

		_, storeKey := newRandKey()
		fileId1 := testutil.NewRandCid().String()
		fileId2 := testutil.NewRandCid().String()
		b1 := testutil.NewRandBlock(128)
		b2 := testutil.NewRandBlock(128)

		aclList := defaultAclList(t, storeKey.SpaceId)
		idRaw, err := aclList.AclState().Identity().Marshall()
		require.NoError(t, err)
		storeKey.GroupId = aclList.AclState().Identity().Account()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		fx.auth.EXPECT().IsAllow(ctx, auth.Action{
			SpaceId: storeKey.SpaceId,
			Op:      "blockPushMany",
			Perm:    authproto.Permission_FileWrite,
		}).Return(true).Times(1)
		fx.expectAddSingleBlock(ctx, addBlockExpectation{
			storeKey: storeKey,
			aclList:  aclList,
			fileId:   fileId1,
			block:    b1,
		})
		fx.expectAddSingleBlock(ctx, addBlockExpectation{
			storeKey: storeKey,
			aclList:  aclList,
			fileId:   fileId2,
			block:    b2,
		})

		resp, err := fx.handler.BlockPushMany(ctx, &fileproto.BlockPushManyRequest{
			FileBlocks: []*fileproto.FileBlocks{
				{
					SpaceId: storeKey.SpaceId,
					FileId:  fileId1,
					Blocks:  []*fileproto.Block{{Cid: b1.Cid().Bytes(), Data: b1.RawData()}},
				},
				{
					SpaceId: storeKey.SpaceId,
					FileId:  fileId2,
					Blocks:  []*fileproto.Block{{Cid: b2.Cid().Bytes(), Data: b2.RawData()}},
				},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	t.Run("blockPushMany multi-space denial prevents partial writes", func(t *testing.T) {
		fx := newFixtureWithAuth(t, false)
		defer fx.Finish(t)

		ctx, key1 := newRandKey()
		space1 := key1.SpaceId
		space2 := testutil.NewRandSpaceId()
		space3 := testutil.NewRandSpaceId()
		b1 := testutil.NewRandBlock(128)
		b2 := testutil.NewRandBlock(128)

		gomock.InOrder(
			fx.auth.EXPECT().IsAllow(ctx, auth.Action{
				SpaceId: space1,
				Op:      "blockPushMany",
				Perm:    authproto.Permission_FileWrite,
			}).Return(true).Times(1),
			fx.auth.EXPECT().IsAllow(ctx, auth.Action{
				SpaceId: space2,
				Op:      "blockPushMany",
				Perm:    authproto.Permission_FileWrite,
			}).Return(false).Times(1),
		)

		resp, err := fx.handler.BlockPushMany(ctx, &fileproto.BlockPushManyRequest{
			FileBlocks: []*fileproto.FileBlocks{
				{
					SpaceId: space1,
					FileId:  "f1",
					Blocks:  []*fileproto.Block{{Cid: b1.Cid().Bytes(), Data: b1.RawData()}},
				},
				{
					SpaceId: space1,
					FileId:  "f2",
					Blocks:  []*fileproto.Block{{Cid: b1.Cid().Bytes(), Data: b1.RawData()}},
				},
				{
					SpaceId: space2,
					FileId:  "f3",
					Blocks:  []*fileproto.Block{{Cid: b2.Cid().Bytes(), Data: b2.RawData()}},
				},
				{
					SpaceId: space3,
					FileId:  "f4",
					Blocks:  []*fileproto.Block{{Cid: b2.Cid().Bytes(), Data: b2.RawData()}},
				},
			},
		})
		require.ErrorIs(t, err, auth.ErrGrantRequired)
		assert.Nil(t, resp)
	})

	t.Run("blockPushMany multi-space all allowed", func(t *testing.T) {
		fx := newFixtureWithAuth(t, false)
		defer fx.Finish(t)

		_, key1 := newRandKey()
		_, key2 := newRandKey()
		acl1 := defaultAclList(t, key1.SpaceId)
		ownerPub := acl1.AclState().Identity()
		idRaw, err := ownerPub.Marshall()
		require.NoError(t, err)
		key1.GroupId = ownerPub.Account()
		key2.GroupId = ownerPub.Account()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		b1 := testutil.NewRandBlock(64)
		b2 := testutil.NewRandBlock(64)

		gomock.InOrder(
			fx.auth.EXPECT().IsAllow(ctx, auth.Action{
				SpaceId: key1.SpaceId,
				Op:      "blockPushMany",
				Perm:    authproto.Permission_FileWrite,
			}).Return(true).Times(1),
			fx.auth.EXPECT().IsAllow(ctx, auth.Action{
				SpaceId: key2.SpaceId,
				Op:      "blockPushMany",
				Perm:    authproto.Permission_FileWrite,
			}).Return(true).Times(1),
		)

		fx.expectAddSingleBlock(ctx, addBlockExpectation{
			storeKey: key1,
			aclList:  acl1,
			fileId:   "f1",
			block:    b1,
		})
		fx.expectAddSingleBlock(ctx, addBlockExpectation{
			storeKey: key2,
			aclList:  acl1,
			fileId:   "f2",
			block:    b2,
		})

		resp, err := fx.handler.BlockPushMany(ctx, &fileproto.BlockPushManyRequest{
			FileBlocks: []*fileproto.FileBlocks{
				{
					SpaceId: key1.SpaceId,
					FileId:  "f1",
					Blocks:  []*fileproto.Block{{Cid: b1.Cid().Bytes(), Data: b1.RawData()}},
				},
				{
					SpaceId: key2.SpaceId,
					FileId:  "f2",
					Blocks:  []*fileproto.Block{{Cid: b2.Cid().Bytes(), Data: b2.RawData()}},
				},
			},
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	t.Run("blockPushMany nil element does not panic", func(t *testing.T) {
		fx := newFixtureWithAuth(t, false)
		defer fx.Finish(t)

		ctx, _ := newRandKey()
		fx.auth.EXPECT().IsAllow(ctx, auth.Action{
			SpaceId: "",
			Op:      "blockPushMany",
			Perm:    authproto.Permission_FileWrite,
		}).Return(true)

		resp, err := fx.handler.BlockPushMany(ctx, &fileproto.BlockPushManyRequest{
			FileBlocks: []*fileproto.FileBlocks{nil},
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	t.Run("blocksBind denied and allowed", func(t *testing.T) {
		fx := newFixtureWithAuth(t, false)
		defer fx.Finish(t)

		_, storeKey := newRandKey()
		fileId := testutil.NewRandCid().String()
		b := testutil.NewRandBlock(64)

		aclList := defaultAclList(t, storeKey.SpaceId)
		idRaw, err := aclList.AclState().Identity().Marshall()
		require.NoError(t, err)
		storeKey.GroupId = aclList.AclState().Identity().Account()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		fx.auth.EXPECT().IsAllow(ctx, auth.Action{
			SpaceId: storeKey.SpaceId,
			Op:      "blocksBind",
			Perm:    authproto.Permission_FileWrite,
		}).Return(false)

		resp, err := fx.handler.BlocksBind(ctx, &fileproto.BlocksBindRequest{
			SpaceId: storeKey.SpaceId,
			FileId:  fileId,
			Cids:    [][]byte{b.Cid().Bytes()},
		})
		require.ErrorIs(t, err, auth.ErrGrantRequired)
		assert.Nil(t, resp)

		fx.auth.EXPECT().IsAllow(ctx, auth.Action{
			SpaceId: storeKey.SpaceId,
			Op:      "blocksBind",
			Perm:    authproto.Permission_FileWrite,
		}).Return(true)
		fx.aclService.EXPECT().ReadList(gomock.Any(), storeKey.SpaceId, gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, fn func(list.AclList) error) error {
				return fn(aclList)
			})
		fx.index.EXPECT().Migrate(ctx, storeKey)
		fx.index.EXPECT().CheckAndMoveOwnership(ctx, storeKey, storeKey.GroupId, gomock.Any()).Return(nil)
		fx.index.EXPECT().CheckLimits(ctx, storeKey)
		cidEntries := &index.CidEntries{}
		fx.index.EXPECT().CidEntries(ctx, []cid.Cid{b.Cid()}).Return(cidEntries, nil)
		fx.index.EXPECT().FileBind(ctx, storeKey, fileId, cidEntries)

		resp, err = fx.handler.BlocksBind(ctx, &fileproto.BlocksBindRequest{
			SpaceId: storeKey.SpaceId,
			FileId:  fileId,
			Cids:    [][]byte{b.Cid().Bytes()},
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	t.Run("spaceLimitSet denied and allowed", func(t *testing.T) {
		fx := newFixtureWithAuth(t, false)
		defer fx.Finish(t)

		_, storeKey := newRandKey()
		aclList := defaultAclList(t, storeKey.SpaceId)
		idRaw, err := aclList.AclState().Identity().Marshall()
		require.NoError(t, err)
		storeKey.GroupId = aclList.AclState().Identity().Account()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		fx.auth.EXPECT().IsAllow(ctx, auth.Action{
			SpaceId: storeKey.SpaceId,
			Op:      "spaceLimitSet",
			Perm:    authproto.Permission_FileWrite,
		}).Return(false)

		resp, err := fx.handler.SpaceLimitSet(ctx, &fileproto.SpaceLimitSetRequest{
			SpaceId: storeKey.SpaceId,
			Limit:   12345,
		})
		require.ErrorIs(t, err, auth.ErrGrantRequired)
		assert.Nil(t, resp)

		fx.auth.EXPECT().IsAllow(ctx, auth.Action{
			SpaceId: storeKey.SpaceId,
			Op:      "spaceLimitSet",
			Perm:    authproto.Permission_FileWrite,
		}).Return(true)
		fx.aclService.EXPECT().ReadList(gomock.Any(), storeKey.SpaceId, gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, fn func(list.AclList) error) error {
				return fn(aclList)
			})
		fx.index.EXPECT().Migrate(ctx, storeKey)
		fx.index.EXPECT().CheckAndMoveOwnership(ctx, storeKey, storeKey.GroupId, gomock.Any()).Return(nil)
		fx.index.EXPECT().SetSpaceLimit(ctx, storeKey, uint64(12345))

		resp, err = fx.handler.SpaceLimitSet(ctx, &fileproto.SpaceLimitSetRequest{
			SpaceId: storeKey.SpaceId,
			Limit:   12345,
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	t.Run("check allowWrite combinations", func(t *testing.T) {
		cases := []struct {
			name     string
			allowed  bool
			enforced bool
			want     bool
		}{
			{name: "allowed and enforced", allowed: true, enforced: true, want: true},
			{name: "allowed and not enforced", allowed: true, enforced: false, want: true},
			{name: "denied and not enforced", allowed: false, enforced: false, want: true},
			{name: "denied and enforced", allowed: false, enforced: true, want: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fx := newFixtureWithAuth(t, false)
				defer fx.Finish(t)

				ctx, _ := newRandKey()
				fx.auth.EXPECT().Inspect(ctx, auth.Action{
					Op:   "check",
					Perm: authproto.Permission_FileWrite,
				}).Return(auth.State{
					Allowed:  tc.allowed,
					Enforced: tc.enforced,
				})

				resp, err := fx.handler.Check(ctx, &fileproto.CheckRequest{})
				require.NoError(t, err)
				assert.Equal(t, tc.want, resp.AllowWrite)
			})
		}
	})

	t.Run("filesDelete admin and read RPCs make zero IsAllow calls", func(t *testing.T) {
		fx := newFixtureWithAuth(t, false)
		defer fx.Finish(t)

		_, storeKey := newRandKey()
		aclList := defaultAclList(t, storeKey.SpaceId)
		idRaw, err := aclList.AclState().Identity().Marshall()
		require.NoError(t, err)
		storeKey.GroupId = aclList.AclState().Identity().Account()
		ctx := peer.CtxWithIdentity(context.Background(), idRaw)

		fx.aclService.EXPECT().ReadList(gomock.Any(), storeKey.SpaceId, gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, fn func(list.AclList) error) error {
				return fn(aclList)
			}).AnyTimes()
		fx.index.EXPECT().Migrate(ctx, storeKey).AnyTimes()
		fx.index.EXPECT().CheckAndMoveOwnership(ctx, storeKey, storeKey.GroupId, gomock.Any()).Return(nil).AnyTimes()

		// FilesDelete
		fx.index.EXPECT().FileUnbind(ctx, storeKey, "f1")
		_, err = fx.handler.FilesDelete(ctx, &fileproto.FilesDeleteRequest{
			SpaceId: storeKey.SpaceId,
			FileIds: []string{"f1"},
		})
		require.NoError(t, err)

		// BlockGet
		b := testutil.NewRandBlock(32)
		fx.index.EXPECT().CidExists(ctx, b.Cid()).Return(true, nil)
		fx.store.EXPECT().Get(ctx, b.Cid()).Return(b, nil)
		getResp, err := fx.handler.BlockGet(ctx, &fileproto.BlockGetRequest{
			SpaceId: storeKey.SpaceId,
			Cid:     b.Cid().Bytes(),
		})
		require.NoError(t, err)
		assert.Equal(t, b.RawData(), getResp.Data)

		// BlocksCheck
		fx.index.EXPECT().CidExistsInSpace(ctx, storeKey, []cid.Cid{b.Cid()}).Return([]cid.Cid{b.Cid()}, nil)
		chkResp, err := fx.handler.BlocksCheck(ctx, &fileproto.BlocksCheckRequest{
			SpaceId: storeKey.SpaceId,
			Cids:    [][]byte{b.Cid().Bytes()},
		})
		require.NoError(t, err)
		require.Len(t, chkResp.BlocksAvailability, 1)

		// FilesInfo
		fx.index.EXPECT().FileInfo(ctx, storeKey, "f1").Return([]index.FileInfo{{BytesUsage: 10, CidsCount: 1}}, nil)
		fiResp, err := fx.handler.FilesInfo(ctx, &fileproto.FilesInfoRequest{
			SpaceId: storeKey.SpaceId,
			FileIds: []string{"f1"},
		})
		require.NoError(t, err)
		require.Len(t, fiResp.FilesInfo, 1)

		// FilesGet
		fx.index.EXPECT().FilesList(ctx, storeKey).Return([]string{"f1", "f2"}, nil)
		stream := &testFilesGetStream{ctx: ctx}
		require.NoError(t, fx.handler.FilesGet(&fileproto.FilesGetRequest{SpaceId: storeKey.SpaceId}, stream))
		assert.Equal(t, []string{"f1", "f2"}, stream.fileIds)

		// SpaceInfo
		fx.index.EXPECT().GroupInfo(ctx, storeKey.GroupId).Return(index.GroupInfo{
			BytesUsage: 10,
			Limit:      100,
			SpaceIds:   []string{storeKey.SpaceId},
		}, nil).Times(2)
		fx.index.EXPECT().SpaceInfo(ctx, storeKey).Return(index.SpaceInfo{BytesUsage: 10}, nil).Times(2)
		_, err = fx.handler.SpaceInfo(ctx, &fileproto.SpaceInfoRequest{SpaceId: storeKey.SpaceId})
		require.NoError(t, err)

		// AccountInfo
		_, err = fx.handler.AccountInfo(ctx, &fileproto.AccountInfoRequest{})
		require.NoError(t, err)

		// AccountLimitSet & BlockDeleteUnbound
		coordCtx := peer.CtxWithPeerId(context.Background(), "coord-peer")
		fx.nodeConf.EXPECT().NodeTypes("coord-peer").Return([]nodeconf.NodeType{nodeconf.NodeTypeCoordinator}).Times(2)
		fx.index.EXPECT().SetGroupLimit(coordCtx, storeKey.GroupId, uint64(999))
		_, err = fx.handler.AccountLimitSet(coordCtx, &fileproto.AccountLimitSetRequest{
			Identity: storeKey.GroupId,
			Limit:    999,
		})
		require.NoError(t, err)

		fx.index.EXPECT().DeleteUnboundCid(coordCtx, b.Cid()).Return(true, nil)
		_, err = fx.handler.BlockDeleteUnbound(coordCtx, &fileproto.BlockDeleteUnboundRequest{Cid: b.Cid().Bytes()})
		require.NoError(t, err)
	})

	t.Run("RequestLog logs grant denials as neutral access denied while preserving request fields", func(t *testing.T) {
		fx := newFixtureWithAuth(t, false)
		defer fx.Finish(t)

		ctx, storeKey := newRandKey()
		b := testutil.NewRandBlock(64)

		fx.auth.EXPECT().IsAllow(ctx, gomock.Any()).Return(false).Times(4)

		_, err := fx.handler.BlockPush(ctx, &fileproto.BlockPushRequest{
			SpaceId: storeKey.SpaceId,
			FileId:  "file-1",
			Cid:     b.Cid().Bytes(),
			Data:    b.RawData(),
		})
		require.ErrorIs(t, err, auth.ErrGrantRequired)
		entry, ok := fx.metric.lastEntry()
		require.True(t, ok)
		assert.Equal(t, "file.blockPush", entry.rpc)
		assert.Equal(t, errAccessDenied.Error(), entry.fields["error"])
		assert.NotContains(t, entry.fields["error"], auth.ErrGrantRequired.Error())
		assert.Equal(t, storeKey.SpaceId, entry.fields["spaceId"])
		assert.Equal(t, "file-1", entry.fields["fileId"])

		_, err = fx.handler.BlockPushMany(ctx, &fileproto.BlockPushManyRequest{
			FileBlocks: []*fileproto.FileBlocks{{
				SpaceId: storeKey.SpaceId,
				FileId:  "file-1",
				Blocks:  []*fileproto.Block{{Cid: b.Cid().Bytes(), Data: b.RawData()}},
			}},
		})
		require.ErrorIs(t, err, auth.ErrGrantRequired)
		entry, ok = fx.metric.lastEntry()
		require.True(t, ok)
		assert.Equal(t, "file.blockPushMany", entry.rpc)
		assert.Equal(t, errAccessDenied.Error(), entry.fields["error"])
		assert.NotContains(t, entry.fields["error"], auth.ErrGrantRequired.Error())

		_, err = fx.handler.BlocksBind(ctx, &fileproto.BlocksBindRequest{
			SpaceId: storeKey.SpaceId,
			FileId:  "file-1",
			Cids:    [][]byte{b.Cid().Bytes()},
		})
		require.ErrorIs(t, err, auth.ErrGrantRequired)
		entry, ok = fx.metric.lastEntry()
		require.True(t, ok)
		assert.Equal(t, "file.blocksBind", entry.rpc)
		assert.Equal(t, errAccessDenied.Error(), entry.fields["error"])
		assert.NotContains(t, entry.fields["error"], auth.ErrGrantRequired.Error())
		assert.Equal(t, storeKey.SpaceId, entry.fields["spaceId"])
		assert.Equal(t, "file-1", entry.fields["fileId"])

		_, err = fx.handler.SpaceLimitSet(ctx, &fileproto.SpaceLimitSetRequest{
			SpaceId: storeKey.SpaceId,
			Limit:   100,
		})
		require.ErrorIs(t, err, auth.ErrGrantRequired)
		entry, ok = fx.metric.lastEntry()
		require.True(t, ok)
		assert.Equal(t, "file.spaceLimitSet", entry.rpc)
		assert.Equal(t, errAccessDenied.Error(), entry.fields["error"])
		assert.NotContains(t, entry.fields["error"], auth.ErrGrantRequired.Error())
	})
}

func TestFileNode_RealAuthIntegration(t *testing.T) {
	const coordPeerId = "12D3KooWKLCajM89S8unbt3tgGbRLgmiWnFZT3adn9A5pQciBSLa"

	for _, enforced := range []bool{true, false} {
		t.Run(fmt.Sprintf("enforced_%v", enforced), func(t *testing.T) {
			ctrl := gomock.NewController(t)
			networkKey, networkPub, err := crypto.GenerateRandomEd25519KeyPair()
			require.NoError(t, err)

			idx := mock_index.NewMockIndex(ctrl)
			st := mock_store.NewMockStore(ctrl)
			aclSrv := mock_acl.NewMockAclService(ctrl)
			nc := mock_nodeconf.NewMockService(ctrl)
			srv := server.New()
			fn := New().(*fileNode)
			a := new(app.App)

			idx.EXPECT().Name().Return(index.CName).AnyTimes()
			idx.EXPECT().Init(gomock.Any()).AnyTimes()
			idx.EXPECT().Run(gomock.Any()).AnyTimes()
			idx.EXPECT().Close(gomock.Any()).AnyTimes()

			st.EXPECT().Name().Return(fileblockstore.CName).AnyTimes()
			st.EXPECT().Init(gomock.Any()).AnyTimes()

			aclSrv.EXPECT().Name().Return(acl.CName).AnyTimes()
			aclSrv.EXPECT().Init(gomock.Any()).AnyTimes()
			aclSrv.EXPECT().Run(gomock.Any()).AnyTimes()
			aclSrv.EXPECT().Close(gomock.Any()).AnyTimes()

			nc.EXPECT().Name().Return(nodeconf.CName).AnyTimes()
			nc.EXPECT().Init(gomock.Any()).AnyTimes()
			nc.EXPECT().Run(gomock.Any()).AnyTimes()
			nc.EXPECT().Close(gomock.Any()).AnyTimes()
			nc.EXPECT().Configuration().Return(nodeconf.Configuration{
				Id:        "conf-1",
				NetworkId: networkPub.Network(),
				Nodes: []nodeconf.Node{
					{PeerId: coordPeerId, Types: []nodeconf.NodeType{nodeconf.NodeTypeCoordinator}},
				},
			}).AnyTimes()
			nc.EXPECT().ObserveChanges(gomock.Any())

			conf := &config.Config{
				Drpc: rpc.Config{Stream: rpc.StreamConfig{MaxMsgSizeMb: 10}},
				Auth: auth.Config{Enforced: enforced},
			}
			a.Register(conf).
				Register(metric.New()).
				Register(nc).
				Register(srv).
				Register(auth.New()).
				Register(idx).
				Register(st).
				Register(aclSrv).
				Register(fn)
			require.NoError(t, a.Start(context.Background()))
			t.Cleanup(func() {
				require.NoError(t, a.Close(context.Background()))
				ctrl.Finish()
			})

			spaceId := testutil.NewRandSpaceId()
			aclList := defaultAclList(t, spaceId)
			ownerPub := aclList.AclState().Identity()
			idRaw, err := ownerPub.Marshall()
			require.NoError(t, err)
			storeKey := index.Key{GroupId: ownerPub.Account(), SpaceId: spaceId}

			aclSrv.EXPECT().ReadList(gomock.Any(), spaceId, gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, cb func(list.AclList) error) error {
					return cb(aclList)
				}).AnyTimes()
			idx.EXPECT().Migrate(gomock.Any(), storeKey).AnyTimes()
			idx.EXPECT().CheckAndMoveOwnership(gomock.Any(), storeKey, storeKey.GroupId, gomock.Any()).Return(nil).AnyTimes()
			idx.EXPECT().CheckLimits(gomock.Any(), storeKey).AnyTimes()
			idx.EXPECT().BlocksLock(gomock.Any(), gomock.Any()).Return(func() {}, nil).AnyTimes()
			idx.EXPECT().BlocksGetNonExistent(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, bs []blocks.Block) ([]blocks.Block, error) { return bs, nil }).AnyTimes()
			st.EXPECT().Add(gomock.Any(), gomock.Any()).AnyTimes()
			idx.EXPECT().BlocksAdd(gomock.Any(), gomock.Any()).AnyTimes()
			idx.EXPECT().OnBlockUploaded(gomock.Any(), gomock.Any()).AnyTimes()
			idx.EXPECT().CidEntriesByBlocks(gomock.Any(), gomock.Any()).Return(&index.CidEntries{}, nil).AnyTimes()
			idx.EXPECT().FileBind(gomock.Any(), storeKey, gomock.Any(), gomock.Any()).AnyTimes()

			now := uint64(time.Now().Unix())
			emptyReceipt, err := auth.IssueReceipt(networkKey, auth.ReceiptParams{
				Account:    ownerPub,
				IssuedAt:   now - 60,
				ValidUntil: now + 3600,
			})
			require.NoError(t, err)
			paidReceipt, err := auth.IssueReceipt(networkKey, auth.ReceiptParams{
				Account:    ownerPub,
				IssuedAt:   now - 60,
				ValidUntil: now + 3600,
				Grants: []*authproto.Grant{{
					Perms:      []authproto.Permission{authproto.Permission_FileWrite},
					ValidUntil: now + 3600,
					Scope:      &authproto.Grant_AllSpaces{AllSpaces: true},
				}},
			})
			require.NoError(t, err)

			baseCtx := peer.CtxWithIdentity(peer.CtxWithPeerId(context.Background(), "client-peer"), idRaw)
			emptyCtx := peer.CtxWithHeaders(baseCtx, map[string][]byte{auth.HeaderSyncReceipt: emptyReceipt})
			paidCtx := peer.CtxWithHeaders(baseCtx, map[string][]byte{auth.HeaderSyncReceipt: paidReceipt})

			b := testutil.NewRandBlock(256)
			pushReq := &fileproto.BlockPushRequest{
				SpaceId: spaceId,
				FileId:  "file-1",
				Cid:     b.Cid().Bytes(),
				Data:    b.RawData(),
			}

			// Missing and empty receipt before any paid receipt is cached for the account.
			for name, clientCtx := range map[string]context.Context{
				"missing": baseCtx,
				"empty":   emptyCtx,
			} {
				chk, cErr := fn.handler.Check(clientCtx, &fileproto.CheckRequest{})
				require.NoError(t, cErr, name)
				assert.Equal(t, !enforced, chk.AllowWrite, name)

				_, pErr := fn.handler.BlockPush(clientCtx, pushReq)
				if enforced {
					require.ErrorIs(t, pErr, auth.ErrGrantRequired, name)
				} else {
					require.NoError(t, pErr, name)
				}
			}

			// Coordinator peer is exempt on invite BlockPush (SpaceId: "", FileId: "").
			coordCtx := peer.CtxWithPeerId(context.Background(), coordPeerId)
			nc.EXPECT().NodeTypes(coordPeerId).Return([]nodeconf.NodeType{nodeconf.NodeTypeCoordinator})
			inviteBlock := testutil.NewRandBlock(128)
			_, err = fn.handler.BlockPush(coordCtx, &fileproto.BlockPushRequest{
				Cid:  inviteBlock.Cid().Bytes(),
				Data: inviteBlock.RawData(),
			})
			require.NoError(t, err)

			// Signed receipt over dRPC server verifies both Auth.CheckAuth and File.BlockPush.
			conn := dialTestDRPC(t, srv, paidCtx)
			authClient := authproto.NewDRPCAuthClient(conn)
			authResp, err := authClient.CheckAuth(context.Background(), &authproto.CheckAuthRequest{
				Perm:    authproto.Permission_FileWrite,
				SpaceId: spaceId,
			})
			require.NoError(t, err)
			assert.True(t, authResp.Allowed)
			assert.Equal(t, enforced, authResp.Enforced)
			assert.Equal(t, authproto.TokenStatus_TokenValid, authResp.Status)

			fileClient := fileproto.NewDRPCFileClient(conn)
			chkResp, err := fileClient.Check(context.Background(), &fileproto.CheckRequest{})
			require.NoError(t, err)
			assert.True(t, chkResp.AllowWrite)

			_, err = fileClient.BlockPush(context.Background(), pushReq)
			require.NoError(t, err)

			// Separate account without a grant over dRPC gets ErrGrantRequired when enforced.
			_, unpaidPub, err := crypto.GenerateRandomEd25519KeyPair()
			require.NoError(t, err)
			unpaidRaw, err := unpaidPub.Marshall()
			require.NoError(t, err)
			unpaidCtx := peer.CtxWithIdentity(peer.CtxWithPeerId(context.Background(), "unpaid-peer"), unpaidRaw)
			unpaidConn := dialTestDRPC(t, srv, unpaidCtx)
			if !enforced {
				aclSrv.EXPECT().Permissions(gomock.Any(), gomock.Any(), spaceId).
					DoAndReturn(func(_ context.Context, identity crypto.PubKey, _ string) (list.AclPermissions, error) {
						assert.True(t, unpaidPub.Equals(identity))
						return list.AclPermissions(list.AclPermissionsWriter), nil
					})
			}
			_, err = fileproto.NewDRPCFileClient(unpaidConn).BlockPush(context.Background(), pushReq)
			if enforced {
				require.Error(t, err)
				assert.True(t, auth.IsGrantDenied(err))
				assert.ErrorIs(t, rpcerr.Unwrap(err), auth.ErrGrantRequired)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func dialTestDRPC(t *testing.T, srv server.DRPCServer, peerCtx context.Context) drpc.Conn {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.ServeConn(peerCtx, serverConn)
	}()
	conn := encoding.WrapConnEncoding(drpcconn.New(clientConn), false)
	t.Cleanup(func() {
		_ = conn.Close()
		_ = serverConn.Close()
		<-done
	})
	return conn
}
